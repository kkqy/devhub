package hub

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (l *imageLibrary) createLinux(in BuildRequest) (ImageJob, error) {
	var j ImageJob
	if in.Activate || in.Source != "" || !diskName.MatchString(in.Parent) {
		return j, errors.New("请选择支持 cloud-init 的本地 Linux qcow2 云镜像")
	}
	in.Firmware = cmp.Or(in.Firmware, "bios")
	in.CPU, in.Memory = cmp.Or(in.CPU, 2), cmp.Or(in.Memory, 2048)
	if !slices.Contains([]string{"bios", "uefi"}, in.Firmware) || in.Memory < 1024 || in.CPU < 1 {
		return j, errors.New("请选择固件，至少分配 1 核和 1024 MiB 内存")
	}
	if err := checkLimits(in.CPU, in.Memory); err != nil {
		return j, err
	}
	in.ISO = ""
	in.Size = 0
	in.Review = false
	l.h.change.Lock()
	defer l.h.change.Unlock()
	j = ImageJob{BuildRequest: in, ID: "build-" + strings.ToLower(rand.Text()[:12]), Created: time.Now()}
	if err := l.admit(l.ctx, &j); err != nil {
		return j, err
	}
	if err := l.registerVersion(j, false); err != nil {
		return j, err
	}
	if j.Stage == "preparing" {
		l.launchJob(j)
	}
	return j, nil
}

func (l *imageLibrary) registerVersion(j ImageJob, inherit bool) error {
	if !diskName.MatchString(j.Name) || j.Name == j.Parent {
		return errors.New("请指定新的 .qcow2 文件名")
	}
	view, err := l.list()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(view.Jobs, func(job ImageJob) bool { return job.Name == j.Name }) || slices.ContainsFunc(view.Disks, func(f ImageFile) bool { return f.Name == j.Name }) {
		return errors.New("目标文件或同名任务已存在")
	}
	i := slices.IndexFunc(view.Disks, func(f ImageFile) bool { return f.Name == j.Parent })
	if i < 0 {
		return errors.New("未找到原始基盘")
	}
	parent := view.Disks[i]
	if parent.OS != "" && j.OS != parent.OS {
		return errors.New("原始基盘的操作系统不匹配")
	}
	password := ""
	if inherit && parent.Job != "" && parent.OS == "windows" {
		password, _ = l.password(parent.Job)
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	_, err = l.h.db.Exec("INSERT INTO image_jobs VALUES(?,?,?)", j.ID, string(b), password)
	return err
}

// 首次启动使用 NoCloud 光盘。Worker 离线安装为 systemd 服务，验证时移除光盘。
const linuxCloudConfig = `#cloud-config
write_files:
  - path: /etc/systemd/system/devhub-worker.service
    permissions: '0644'
    content: |
      [Unit]
      Description=DevHub Worker
      After=network.target
      [Service]
      WorkingDirectory=/workspace
      ExecStart=/usr/local/bin/devhub-worker guest
      Restart=on-failure
      [Install]
      WantedBy=multi-user.target
runcmd:
  - |
    set -eu
    mkdir -p /workspace /run/devhub-seed
    mount -o ro -L cidata /run/devhub-seed
    install -m 0755 /run/devhub-seed/devhub-worker /usr/local/bin/devhub-worker
    umount /run/devhub-seed
    systemctl daemon-reload
    systemctl enable --now devhub-worker.service
`

func (l *imageLibrary) seedLinux(ctx context.Context, j ImageJob) error {
	dir := l.directory(j.ID)
	linuxWorker := strings.TrimSuffix(l.worker, ".exe")
	if d, ok := l.runtime.(*Docker); ok {
		linuxWorker = d.worker
	}
	if _, err := os.Stat(linuxWorker); err != nil {
		return fmt.Errorf("找不到 Linux Worker，%w", err)
	}
	origin := filepath.Join(l.dir, j.Parent)
	if err := convertDisk(ctx, origin, filepath.Join(dir, "disk.qcow2")); err != nil {
		return err
	}
	seed, err := os.MkdirTemp(dir, "cloud-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(seed)
	if err = os.WriteFile(filepath.Join(seed, "user-data"), []byte(linuxCloudConfig), 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(seed, "meta-data"), []byte("instance-id: "+j.ID+"\n"), 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "xorriso", "-as", "mkisofs", "-V", "cidata", "-R", "-J", "-o", filepath.Join(dir, "answer.iso"), "-graft-points", "/="+seed, "/devhub-worker="+linuxWorker)
	if body, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("生成 Linux 初始化光盘失败，%w %s", err, body)
	}
	return nil
}
func convertDisk(ctx context.Context, src, dst string) error {
	cmd := exec.CommandContext(ctx, "qemu-img", "convert", "-m", "1", "-f", "qcow2", "-O", "qcow2", src, dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("转换虚拟机磁盘失败，%w %s", err, out)
	}
	return nil
}

type exportRequest struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (l *imageLibrary) export(ctx context.Context, in exportRequest) (ImageJob, error) {
	var j ImageJob
	h := l.h
	h.change.Lock()
	defer h.change.Unlock()
	m, e, err := h.resolve(ctx, in.Machine)
	if err != nil {
		return j, err
	}
	d, ok := l.runtime.(*Docker)
	if m.Kind != "vm" || m.State != "exited" || e.Node != localNode || !ok {
		return j, errors.New("请选择中心宿主机上已停止的虚拟机")
	}
	a, _ := owner(m, e)
	j = ImageJob{ID: "build-" + strings.ToLower(rand.Text()[:12]), Stage: "exporting", Created: time.Now(),
		BuildRequest: BuildRequest{Name: in.Name, OS: a.OS, Parent: a.Image, Firmware: a.Firmware, Version: in.Version}}
	if err = l.registerVersion(j, true); err != nil {
		return j, err
	}
	e.Phase = "exporting"
	if err = h.save(e); err != nil {
		_, _ = h.db.Exec("DELETE FROM image_jobs WHERE id=?", j.ID)
		return j, err
	}
	work := j
	h.run(e, actor(ctx).Name, "另存虚拟机基盘", func(ctx context.Context, e *Environment) error {
		err := l.exportDisk(ctx, d, m.ID, &work)
		if err != nil {
			work.Problem = err.Error()
			return errors.Join(err, l.persist(&work, "failed"))
		}
		return nil
	})
	return j, nil
}

func (l *imageLibrary) exportDisk(ctx context.Context, d *Docker, id string, j *ImageJob) error {
	work := l.directory(j.ID)
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	parent := filepath.Join(l.dir, j.Parent)
	files := []string{"disk.qcow2"}
	if st, err := os.Stat(parent + ".state"); err == nil && st.IsDir() {
		files = append(files, "firmware")
	}
	for _, name := range files {
		r, err := d.request(ctx, http.MethodGet, "/containers/"+id+"/archive?path="+url.QueryEscape("/data/"+name), nil)
		if err != nil {
			return err
		}
		err = copyDiskFile(root, r, name)
		r.Close()
		if err != nil {
			return err
		}
	}
	// 只改临时差分盘副本的父盘路径，随后把完整磁盘合并到一个新文件。
	overlay := filepath.Join(work, "overlay.qcow2")
	cmd := exec.CommandContext(ctx, "qemu-img", "rebase", "-u", "-f", "qcow2", "-F", "qcow2", "-b", parent, overlay)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("无法关联原基盘，%w %s", err, b)
	}
	if err = convertDisk(ctx, overlay, filepath.Join(work, "disk.qcow2")); err != nil {
		return err
	}
	return l.publish(j)
}
func copyDiskFile(root *os.Root, r io.Reader, name string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		path := strings.TrimPrefix(hdr.Name, "./")
		if name == "disk.qcow2" && path == name {
			path = "overlay.qcow2"
		} else if name != "firmware" || !strings.HasPrefix(path, "firmware/") {
			return errors.New("虚拟机归档中含未知文件")
		}
		if err = root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		dst, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, tr)
		if err = errors.Join(err, dst.Close()); err != nil {
			return err
		}
	}
}
