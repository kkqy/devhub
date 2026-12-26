package hub

import (
	"encoding/json"
	"fmt"
	"io"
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
