package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// 同一节点上的快照由专用 Docker 镜像和各匿名卷的 tar 文件组成。虚拟机的差分盘和固件在可写层内。
type Checkpoint struct {
	Key     string   `json:"key"`
	Image   string   `json:"image"`
	Volumes []string `json:"volumes,omitempty"`
}
type checkpointEngine interface {
	checkpoint(context.Context, string, nodeRequest) (Checkpoint, error)
}

var snapshotKey = regexp.MustCompile(`^snap-[a-z0-9]{12}-[a-z][a-z0-9-]{0,39}$`)

func (d *Docker) checkpoint(ctx context.Context, action string, in nodeRequest) (Checkpoint, error) {
	item := in.Checkpoint
	if !snapshotKey.MatchString(item.Key) {
		return item, errors.New("快照标识无效")
	}
	image := "devhub-snapshot:" + item.Key
	dir := filepath.Join(d.images, ".snapshots", item.Key)
	archive := func(i int) string { return filepath.Join(dir, fmt.Sprintf("%d.tar", i)) }
	switch action {
	case "capture":
		var info struct {
			ID     string
			State  struct{ Running bool }
			Config struct{ Labels map[string]string }
			Mounts []struct{ Type, Destination string }
		}
		if err := d.api(ctx, "GET", "/containers/"+in.ID+"/json", nil, &info); err != nil {
			return item, err
		}
		if info.ID != in.ID || info.Config.Labels[envLabel] != in.Env || info.Config.Labels[roleLabel] != in.Spec.Role || info.State.Running {
			return item, errors.New("请先停止正确的目标机器")
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return item, err
		}
		for _, mount := range info.Mounts {
			if mount.Type != "volume" {
				continue
			}
			r, err := d.request(ctx, "GET", "/containers/"+in.ID+"/archive?path="+url.QueryEscape(mount.Destination+"/."), nil)
			if err != nil {
				return item, err
			}
			f, err := os.OpenFile(archive(len(item.Volumes)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				r.Close()
				return item, err
			}
			_, err = io.Copy(f, r)
			if err = errors.Join(err, f.Close(), r.Close()); err != nil {
				return item, err
			}
			item.Volumes = append(item.Volumes, mount.Destination)
		}
		var saved struct{ ID string }
		err := d.api(ctx, "POST", "/commit?container="+url.QueryEscape(in.ID)+"&repo=devhub-snapshot&tag="+item.Key+"&pause=false", map[string]any{}, &saved)
		item.Image = saved.ID
		return item, err
	case "remove":
		err := d.api(ctx, "DELETE", "/images/"+image, nil, nil)
		if err != nil && !notFound(err) {
			return item, err
		}
		return item, os.RemoveAll(dir)
	case "verify", "restore":
		var meta struct{ ID string }
		if err := d.api(ctx, "GET", "/images/"+image+"/json", nil, &meta); err != nil {
			return item, err
		}
		if meta.ID == "" || meta.ID != item.Image {
			return item, errors.New("快照镜像发生变化")
		}
		for i := range item.Volumes {
			if _, err := os.Stat(archive(i)); err != nil {
				return item, err
			}
		}
		if action == "verify" {
			return item, nil
		}
		if !roleName.MatchString(in.Env) || !strings.HasPrefix(in.Env, "env-") {
			return item, errors.New("目标环境无效")
		}
		if err := in.Spec.prepare(); err != nil {
			return item, err
		}
		in.Spec.accel = in.Accel
		id, err := d.createFrom(ctx, in.Env, in.Spec, item.Image)
		if err != nil {
			return item, err
		}
		for i, dest := range item.Volumes {
			f, err := os.Open(archive(i))
			if err == nil {
				err = d.api(ctx, "PUT", "/containers/"+id+"/archive?copyUIDGID=true&path="+url.QueryEscape(dest), f, nil)
				f.Close()
			}
			if err != nil {
				return item, errors.Join(err, d.Action(context.WithoutCancel(ctx), id, "delete"))
			}
		}
		return Checkpoint{Image: id}, nil
	default:
		return item, errors.New("未知快照操作")
	}
}

func (r *remoteEngine) checkpoint(ctx context.Context, op string, in nodeRequest) (Checkpoint, error) {
	var result Checkpoint
	in.Action = op
	err := r.call(ctx, "checkpoint", in, &result)
	return result, err
}
func (d *demoEngine) checkpoint(ctx context.Context, action string, in nodeRequest) (Checkpoint, error) {
	if action == "restore" {
		id, err := d.Create(ctx, in.Env, in.Spec)
		return Checkpoint{Image: id}, err
	}
	if !slices.Contains([]string{"verify", "remove", "capture"}, action) {
		return Checkpoint{}, errors.New("未知的快照操作")
	}
	return Checkpoint{Image: "demo", Key: in.Checkpoint.Key}, nil
}
