package hub

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func smallDisk(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("需要 qemu-img")
	}
	path := filepath.Join(dir, "origin.qcow2")
	if b, err := exec.Command("qemu-img", "create", "-f", "qcow2", path, "8M").CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	return path
}

type cloudProbe struct{ buildProbe }

func (c *cloudProbe) launch(ctx context.Context, j ImageJob, verify bool) (string, error) {
	dir := filepath.Join(c.dir, "."+j.ID)
	disc := filepath.Join(dir, "answer.iso")
	if !verify {
		listing, err := exec.CommandContext(ctx, "xorriso", "-indev", disc, "-ls", "/").Output()
		if err != nil {
			return "", err
		}
		for _, name := range []string{"devhub-worker", "meta-data", "user-data"} {
			if !bytes.Contains(listing, []byte(name)) {
				return "", errors.New("缺少 " + name)
			}
		}
		c.boot = append(c.boot, "install")
	} else {
		if _, err := os.Stat(disc); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("验证前未移除初始化光盘")
		}
		c.boot = append(c.boot, "verify")
	}
	c.running = true
	return c.boot[len(c.boot)-1], nil
}

func TestLinuxSeedColdBoot(t *testing.T) {
	if _, err := exec.LookPath("xorriso"); err != nil {
		t.Skip("需要 xorriso")
	}
	dir := t.TempDir()
	smallDisk(t, dir)
	worker := filepath.Join(dir, "worker")
	if err := os.WriteFile(worker, []byte("测试二进制"), 0755); err != nil {
		t.Fatal(err)
	}
	runtime := &cloudProbe{buildProbe{dir: dir}}
	h := testPool(t, &demoEngine{samples: map[string]Sample{}}, ":memory:")
	if err := h.openImages(dir, worker+".exe", runtime); err != nil {
		t.Fatal(err)
	}
	h.images.interval = time.Millisecond
	api := h.Handler()
	settingsRequest(t, api, localNode, `{"max_vms":0}`, 200)
	j, err := h.images.create(BuildRequest{OS: "linux", Parent: "origin.qcow2", Name: "dev.qcow2", Version: "v1"}, false)
	if err != nil || j.Stage != "waiting" {
		t.Fatalf("制作机绕过配额 %+v %v", j, err)
	}
	settingsRequest(t, api, localNode, `{"max_vms":1}`, 200)
	h.maintain(t.Context())
	h.jobs.Wait()
	current, err := h.images.get(j.ID)
	if err != nil || current.Stage != "ready" || !slices.Equal(runtime.boot, []string{"install", "verify"}) {
		t.Fatal(current, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "dev.qcow2.state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Linux 版本不应携带 Windows 固件")
	}
	view, err := h.images.list()
	if err != nil || view.Disks[0].Version != "v1" || view.Disks[0].OS != "linux" || view.Disks[0].Parent != "origin.qcow2" {
		t.Fatal(view.Disks, err)
	}
}

func TestExportStandaloneDisk(t *testing.T) {
	if _, err := exec.LookPath("qemu-io"); err != nil {
		t.Skip("需要 qemu-io")
	}
	dir := t.TempDir()
	base := smallDisk(t, dir)
	overlay := filepath.Join(dir, "test-overlay")
	if out, err := exec.Command("qemu-io", "-f", "qcow2", "-c", "write -P 0x11 0 4096", base).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, overlay).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command("qemu-io", "-f", "qcow2", "-c", "write -P 0x33 4096 4096", overlay).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	data, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err = tw.WriteHeader(&tar.Header{Name: "disk.qcow2", Mode: 0600, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err = tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = tw.Close(); err != nil {
		t.Fatal(err)
	}
	d := &Docker{images: dir, client: &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/archive") || req.URL.Query().Get("path") != "/data/disk.qcow2" {
			t.Fatal(req.URL)
		}
		return response(buf.String()), nil
	})}}
	h := testPool(t, &demoEngine{samples: map[string]Sample{}}, ":memory:")
	if err = h.openImages(dir, "", d); err != nil {
		t.Fatal(err)
	}
	j := ImageJob{ID: "build-test", Stage: "exporting", BuildRequest: BuildRequest{Name: "new.qcow2", Parent: "origin.qcow2", OS: "linux", Firmware: "bios"}}
	if err = h.images.registerVersion(j, true); err != nil {
		t.Fatal(err)
	}
	if err = h.images.exportDisk(t.Context(), d, "client", &j); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(base, base+".old"); err != nil {
		t.Fatal(err)
	}
	args := []string{"-r", "-f", "qcow2", "-c", "read -P 0x11 0 4096", "-c", "read -P 0x33 4096 4096", filepath.Join(dir, j.Name)}
	if out, err := exec.Command("qemu-io", args...).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
