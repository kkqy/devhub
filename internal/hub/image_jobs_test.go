package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"devhub/internal/winimage"
)

// 模拟安装机的开关机和激活结果，使用真实的镜像目录、应答光盘及 SQLite。
type buildProbe struct {
	dir         string
	boot        []string
	running     bool
	activation  string
	waitSeconds int
	requests    []string
}

func (b *buildProbe) launch(_ context.Context, j ImageJob, verify bool) (string, error) {
	dir := filepath.Join(b.dir, "."+j.ID)
	_, err := os.Stat(filepath.Join(dir, "answer.iso"))
	if verify {
		if !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("验证仍然挂载了应答光盘")
		}
		b.boot = append(b.boot, "verify")
	} else {
		if err != nil {
			return "", err
		}
		files, err := exec.Command("xorriso", "-indev", filepath.Join(dir, "answer.iso"), "-ls", "/").Output()
		if err != nil || bytes.Contains(files, []byte("ActivateEvaluation.cmd")) != j.Activate {
			return "", errors.New("辅助光盘中的激活脚本与制作选项不符")
		}
		if err = os.Mkdir(filepath.Join(dir, "firmware"), 0700); err != nil {
			return "", err
		}
		if err = os.WriteFile(filepath.Join(dir, "disk.qcow2"), []byte("磁盘"), 0600); err != nil {
			return "", err
		}
		b.boot = append(b.boot, "install")
	}
	b.running = true
	return b.boot[len(b.boot)-1], nil
}

func (b *buildProbe) status(context.Context, ImageJob) (bool, bool, error) {
	return b.running, b.running, nil
}

func (b *buildProbe) Request(_ context.Context, id, op, path string, in io.Reader, out io.Writer) error {
	b.requests = append(b.requests, id+"/"+op)
	if op == "log_wait" {
		var wait struct {
			Timeout int `json:"timeout_seconds"`
		}
		if err := json.NewDecoder(in).Decode(&wait); err != nil {
			return err
		}
		b.waitSeconds = wait.Timeout
		if b.activation == "timeout" {
			return errors.New("等待日志超时")
		}
	}
	if op == "download" && path == `C:\DevHub\activation.txt` {
		_, err := io.WriteString(out, b.activation+"\r\n")
		return err
	}
	return nil
}

func (b *buildProbe) powerOff(context.Context, ImageJob) error      { b.running = false; return nil }
func (b *buildProbe) removeBuilder(context.Context, ImageJob) error { return nil }

func prepareBuild(t *testing.T, iso string) (*Hub, *buildProbe) {
	t.Helper()
	if _, err := exec.LookPath("xorriso"); err != nil {
		t.Skip("需要 xorriso 才能检查辅助光盘")
	}
	dir := t.TempDir()
	h, err := Open(":memory:", &demoEngine{samples: map[string]Sample{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	runtime := &buildProbe{dir: dir}
	worker := filepath.Join(dir, "worker.exe")
	if err := os.WriteFile(worker, []byte("测试 Worker"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.openImages(dir, worker, runtime); err != nil {
		t.Fatal(err)
	}
	l := h.images
	l.interval = time.Millisecond
	media := make([]byte, 36<<10)
	copy(media[16*2048+1:], "CD001")
	if err := l.upload(iso, bytes.NewReader(media)); err != nil {
		t.Fatal(err)
	}
	if err := l.upload(iso, bytes.NewReader(media)); err == nil {
		t.Fatal("覆盖了已有介质")
	}
	return h, runtime
}

func waitForBuild(t *testing.T, l *imageLibrary, id string) ImageJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		current, err := l.get(id)
		if err != nil {
			t.Fatal(err)
		}
		if current.Stage == "review" || current.Stage == "ready" {
			return current
		}
		if current.Stage == "failed" || time.Now().After(deadline) {
			t.Fatalf("未完成桌面验证 %v", current)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBuildAndUseImage(t *testing.T) {
	in := BuildRequest{ISO: "原版.iso", Name: "windows.qcow2", Language: "zh-CN", Review: true}
	h, runtime := prepareBuild(t, in.ISO)
	l, dir := h.images, runtime.dir
	if _, err := l.create(in, false); err == nil {
		t.Fatal("未确认许可就开始安装")
	}
	in.Accepted = true
	in.Activate = true
	if _, err := l.create(in, false); err == nil {
		t.Fatal("不允许为本地 ISO 申请激活")
	}
	in.Activate = false
	j, err := l.create(in, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.create(in, false); err == nil {
		t.Fatal("允许了同名任务")
	}
	if err := l.removeFile(in.ISO); err == nil {
		t.Fatal("删除了安装中的介质")
	}
	if current := waitForBuild(t, l, j.ID); current.Stage != "review" || current.Container != "verify" {
		t.Fatal("预装软件前应移除安装介质并联网启动")
	}
	if _, err := os.Stat(filepath.Join(dir, in.Name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("确认前发布了磁盘")
	}
	password, err := l.password(j.ID)
	if err != nil || password == "" {
		t.Fatal("未创建专用密码")
	}
	handler := h.Handler()
	for _, path := range []string{"/api/state", "/api/images"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", path, nil))
		if res.Code != 200 || strings.Contains(res.Body.String(), password) {
			t.Fatalf("状态接口异常或包含测试密码 %s", path)
		}
	}
	if err := l.action(t.Context(), j.ID, "save"); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	current, err := l.get(j.ID)
	if err != nil || current.Stage != "ready" || !slices.Equal(runtime.boot, []string{"install", "verify", "verify"}) {
		t.Fatalf("预装软件后未重新启动验证 %v %v", current, err)
	}
	if len(runtime.requests) != 0 {
		t.Fatal("未选择激活时不应等待激活结果")
	}
	if _, err := l.create(in, false); err == nil {
		t.Fatal("允许制作同名基盘")
	}
	e, err := h.Acquire(Create{Name: "联调", Machines: []Spec{{Role: "client", Kind: "vm", Image: in.Name}}}, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if e.Machines[0].Firmware != "uefi" {
		t.Fatal("未自动选用制作时的 UEFI 固件")
	}
	if err := l.removeFile(in.Name); err == nil {
		t.Fatal("删除了环境正在使用的基盘")
	}
	if _, err := h.Modify(e.ID, "release", "MCP", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	for _, file := range []string{in.Name, in.ISO} {
		if err := l.removeFile(file); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.password(j.ID); err == nil {
		t.Fatal("删除基盘后仍能读到密码")
	}
	if _, err := os.Stat(filepath.Join(dir, in.Name+".state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("删除基盘后仍留有固件目录")
	}
}

func TestEvaluationActivation(t *testing.T) {
	for _, tc := range []struct {
		accel, result string
		waitSeconds   int
	}{
		{"tcg", "done-activated", 1800},
		{"tcg", "timeout", 1800},
		{"kvm", "done-failed", 600},
	} {
		t.Run(tc.accel+"/"+tc.result, func(t *testing.T) {
			t.Setenv("DEVHUB_VM_ACCEL", "kvm")
			in := BuildRequest{Source: winimage.Sources[0].ID, Name: "windows.qcow2", Accepted: true, Activate: true}
			h, runtime := prepareBuild(t, in.Source+".iso")
			if tc.accel == "tcg" {
				settingsRequest(t, h.Handler(), localNode, `{"accel":"tcg"}`, 200)
			}
			runtime.activation = tc.result
			l := h.images
			j, err := l.create(in, false)
			if err != nil {
				t.Fatal(err)
			}
			current := waitForBuild(t, l, j.ID)
			if tc.result != "done-activated" {
				if current.Stage != "review" || current.Container != "verify" || current.Activate || !strings.Contains(current.Problem, "激活") {
					t.Fatalf("激活失败后应保留联网桌面并提示处理 %v", current)
				}
				if err := l.action(t.Context(), j.ID, "save"); err != nil {
					t.Fatal(err)
				}
			} else if current.Stage != "ready" {
				t.Fatal("激活成功后应自动保存")
			}
			h.jobs.Wait()
			current, err = l.get(j.ID)
			if err != nil || current.Stage != "ready" || current.Problem != "" {
				t.Fatalf("基盘未正常发布 %v %v", current, err)
			}
			if runtime.waitSeconds != tc.waitSeconds {
				t.Fatalf("激活等待上限为 %d 秒，预期 %d 秒", runtime.waitSeconds, tc.waitSeconds)
			}
			want := []string{"verify/log_wait"}
			if tc.result != "timeout" {
				want = append(want, "verify/download")
			}
			if !slices.Equal(runtime.requests, want) {
				t.Fatalf("仅应在第一次联网登录时等待激活结果 %v", runtime.requests)
			}
		})
	}
}

func TestInterruptedDownload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hub.db")
	open := func() *Hub {
		h, err := Open(path, &demoEngine{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.openImages(dir, "", &buildProbe{}); err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	source := winimage.Sources[0]
	j := ImageJob{ID: "build-test", Stage: "downloading", BuildRequest: BuildRequest{Source: source.ID, ISO: source.ID + ".iso"}}
	body, _ := json.Marshal(j)
	if _, err := h.db.Exec("INSERT INTO image_jobs VALUES (?,?,?)", j.ID, string(body), ""); err != nil {
		t.Fatal(err)
	}
	part := winimage.PartPath(dir, source)
	if err := os.WriteFile(part, []byte("1234567"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = open()
	defer h.Close()
	list := h.imageList()
	if len(list.Jobs) != 1 || list.Jobs[0].Stage != "paused" || list.Jobs[0].Received != 7 || len(list.Media) != 0 {
		t.Fatalf("重启后未保留下载进度 %v", list)
	}
	if err := h.images.action(t.Context(), j.ID, "discard"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("放弃下载后仍然占用空间")
	}
}

func TestMissingDiskBeforeProvision(t *testing.T) {
	engine := &demoEngine{samples: map[string]Sample{}}
	h, err := Open(":memory:", engine, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.openImages(t.TempDir(), "", &buildProbe{}); err != nil {
		t.Fatal(err)
	}
	server := Spec{Role: "server", Kind: "container", Image: "ubuntu"}
	client := Spec{Role: "client", Kind: "vm", Image: "missing.qcow2"}
	_, err = h.Acquire(Create{Name: "联调", Machines: []Spec{server, client}}, "MCP")
	if err == nil || !strings.Contains(err.Error(), client.Image) {
		t.Fatalf("缺少基盘时应直接返回文件名，%v", err)
	}
	h.jobs.Wait()
	state, err := h.State(t.Context())
	if err != nil || len(state.Environments) != 0 || len(state.Machines) != 0 {
		t.Fatal("基盘缺失时不应登记环境或启动 Linux 容器")
	}
	e, err := h.Acquire(Create{Name: "服务端", Machines: []Spec{server}}, "Web")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if _, err = h.Modify(e.ID, "add", "Web", &client); err == nil {
		t.Fatal("追加机器也需要检查基盘")
	}
	existing, err := h.get(e.ID)
	if err != nil || existing.Phase != "active" || len(existing.Machines) != 1 {
		t.Fatal("追加失败不应改变已有环境")
	}
}
