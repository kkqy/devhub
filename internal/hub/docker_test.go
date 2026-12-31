package hub

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 直接检查发给 Docker 的参数，不启动虚拟机。
type createProbe struct {
	images      string
	Healthcheck struct{ StartPeriod time.Duration }
	StopTimeout int
}

func (p *createProbe) RoundTrip(req *http.Request) (*http.Response, error) {
	body := `{"Id":"test"}`
	if req.Method == "GET" {
		// 在容器内运行测试时，DevHub 会先查询自身的挂载目录。
		body = fmt.Sprintf(`{"Mounts":[{"Destination":%q,"Source":"/images"}]}`, p.images)
	} else {
		defer req.Body.Close()
		if err := json.NewDecoder(req.Body).Decode(p); err != nil {
			return nil, err
		}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestVMStartPeriod(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "base.qcow2"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		accel, guest string
		start        time.Duration
		stop         int
	}{
		{"kvm", "windows", 5 * time.Minute, 60},
		{"kvm", "linux", 90 * time.Second, 60},
		{"tcg", "windows", 15 * time.Minute, 300},
	} {
		t.Run(tc.accel+"/"+tc.guest, func(t *testing.T) {
			t.Setenv("DEVHUB_VM_ACCEL", tc.accel)
			probe := &createProbe{images: dir}
			d := &Docker{images: dir, client: &http.Client{Transport: probe}}
			_, err := d.Create(t.Context(), "test", Spec{Kind: "vm", OS: tc.guest, Role: "client", Image: "base.qcow2"})
			if err != nil {
				t.Fatal(err)
			}
			if probe.Healthcheck.StartPeriod != tc.start || probe.StopTimeout != tc.stop {
				t.Fatalf("启动宽限期为 %v，关机等待上限为 %d 秒", probe.Healthcheck.StartPeriod, probe.StopTimeout)
			}
		})
	}
}

// 用真实 Unix 套接字验证切换协议、半关闭输入和多路输出，避免把诊断文本混入文件。
func TestExecStreams(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "engine.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1.44/containers/client/exec", func(w http.ResponseWriter, r *http.Request) {
		var cfg struct {
			Cmd         []string
			AttachStdin bool
		}
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil || !cfg.AttachStdin || len(cfg.Cmd) != 4 || cfg.Cmd[0] != "/devhub-worker" {
			t.Errorf("Worker 参数错误 %+v %v", cfg, err)
			http.Error(w, "请求错误", 400)
			return
		}
		fmt.Fprintf(w, `{"Id":%q}`, cfg.Cmd[2])
	})
	mux.HandleFunc("POST /v1.44/exec/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "tcp" {
			t.Error("没有请求切换到双向字节流")
		}
		_, _ = io.Copy(io.Discard, r.Body)
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		body, err := io.ReadAll(rw)
		if err != nil || string(body) != "a\x00b" {
			t.Errorf("请求内容不完整 %q %v", body, err)
		}
		frame := func(stream byte, data string) {
			var header [8]byte
			header[0] = stream
			binary.BigEndian.PutUint32(header[4:], uint32(len(data)))
			_, _ = conn.Write(header[:])
			_, _ = io.WriteString(conn, data)
		}
		frame(2, "oops")
		frame(1, "\x00\xff")
		frame(1, "Z")
	})
	mux.HandleFunc("GET /v1.44/exec/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "fail" {
			fmt.Fprint(w, `{"ExitCode":1}`)
		} else {
			fmt.Fprint(w, `{"ExitCode":0}`)
		}
	})
	server := &http.Server{Handler: mux}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	d := NewDocker(socket, "", "", "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := d.Request(ctx, "client", "download", "", strings.NewReader("a\x00b"), &out); err != nil || out.String() != "\x00\xffZ" {
		t.Fatalf("标准输出损坏 %q %v", out.Bytes(), err)
	}
	if err := d.Request(ctx, "client", "fail", "", strings.NewReader("a\x00b"), io.Discard); err == nil || err.Error() != "oops" {
		t.Fatal("未返回 Worker 的错误文本", err)
	}
}
