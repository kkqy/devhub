package hub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const builderLabel = "devhub.image-build"

// 安装盘目录只属于这一次制作。验证阶段不挂载安装 ISO 或应答光盘。
func (d *Docker) launch(ctx context.Context, j ImageJob, verify bool) (string, error) {
	root, err := d.imageSource(ctx, ".")
	if err != nil {
		return "", err
	}
	args := []string{"verify", strconv.Itoa(j.CPU), strconv.Itoa(j.Memory)}
	mounts := []map[string]any{{"Type": "bind", "Source": filepath.Join(root, "."+j.ID), "Target": "/data"}}
	if j.OS == "linux" {
		args = []string{"linux-verify", strconv.Itoa(j.CPU), strconv.Itoa(j.Memory), j.Firmware}
		if !verify {
			args[0] = "linux-init"
		}
	} else if !verify {
		args[0] = "install"
		args = append(args, strconv.Itoa(j.Size))
		mounts = append(mounts, map[string]any{"Type": "bind", "Source": filepath.Join(root, j.ISO), "Target": "/data/install.iso", "ReadOnly": true})
	}
	host := map[string]any{"Mounts": mounts, "Memory": int64(j.Memory+512) << 20, "NanoCpus": int64(j.CPU) * 1e9}
	cfg := map[string]any{
		"Image": d.vm, "Entrypoint": []string{"/devhub-vm"}, "Cmd": args, "WorkingDir": "/data",
		"Labels": map[string]string{builderLabel: j.ID}, "HostConfig": host, "StopTimeout": 90,
		"Healthcheck": map[string]any{"Test": []string{"CMD", "/devhub-worker", "ping"}, "Interval": 10 * time.Second, "Timeout": 5 * time.Second, "StartPeriod": 30 * time.Minute, "Retries": 3},
	}
	vmDevice(host, cfg)
	var result struct{ ID string }
	if err := d.api(ctx, "POST", "/containers/create?name=devhub-"+j.ID, cfg, &result); err != nil {
		return "", err
	}
	return result.ID, d.Action(ctx, result.ID, "start")
}

func vmDevice(host, cfg map[string]any) {
	if os.Getenv("DEVHUB_VM_ACCEL") == "tcg" {
		cfg["Env"] = []string{"DEVHUB_VM_ACCEL=tcg"}
	} else {
		host["Devices"] = []map[string]string{{"PathOnHost": "/dev/kvm", "PathInContainer": "/dev/kvm", "CgroupPermissions": "rw"}}
	}
}

type builderInfo struct {
	ID     string
	Config struct{ Labels map[string]string }
	State  struct {
		Running  bool
		ExitCode int
		Error    string
		Health   struct{ Status string }
	}
}

func (d *Docker) builder(ctx context.Context, j ImageJob) (builderInfo, error) {
	var info builderInfo
	err := d.api(ctx, "GET", "/containers/"+j.Container+"/json", nil, &info)
	if err == nil && (j.Container == "" || info.ID != j.Container || info.Config.Labels[builderLabel] != j.ID) {
		err = errors.New("安装虚拟机与制作任务不匹配")
	}
	return info, err
}

func (d *Docker) status(ctx context.Context, j ImageJob) (bool, bool, error) {
	info, err := d.builder(ctx, j)
	if err != nil {
		return false, false, err
	}
	if !info.State.Running {
		if info.State.ExitCode != 0 {
			logs, _ := d.Logs(ctx, j.Container, 8)
			return false, false, fmt.Errorf("安装虚拟机异常退出（%d）%s %s", info.State.ExitCode, info.State.Error, logs)
		}
		return false, false, nil
	}
	if (j.Stage != "installing" && j.Stage != "verifying") || info.State.Health.Status != "healthy" {
		return true, false, nil
	}
	if j.OS == "linux" {
		return true, true, nil
	}
	var screen bytes.Buffer
	if err := d.Request(ctx, j.Container, "screenshot", "", nil, &screen); err != nil {
		return true, false, nil
	}
	_, err = png.DecodeConfig(&screen)
	return true, err == nil, nil
}

func (d *Docker) powerOff(ctx context.Context, j ImageJob) error {
	if _, err := d.builder(ctx, j); err != nil {
		return err
	}
	return d.Request(ctx, j.Container, "shutdown", "", nil, io.Discard)
}

func (d *Docker) removeBuilder(ctx context.Context, j ImageJob) error {
	if _, err := d.builder(ctx, j); err != nil {
		if notFound(err) {
			return nil
		}
		return err
	}
	return d.Action(ctx, j.Container, "delete")
}
