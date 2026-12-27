package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 同 ID 的 Web 修改要跨重启生效，不能写回内置模板或改变已经分配的机器。
func TestTemplateOverrideAndRollback(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "hub.db")
	engine := &demoEngine{samples: map[string]Sample{}}
	defaults := []Template{{ID: "linux", Name: "内置配置", Machines: []Spec{{Kind: "container", Role: "server", Image: "old"}}}}
	open := func() *Hub {
		h, err := Open(file, engine, defaults)
		if err != nil {
			t.Fatal(err)
		}
		h.demo = true
		return h
	}
	h := open()
	defer func() { h.Close() }()
	request := func(method string, body io.Reader) string {
		t.Helper()
		res := httptest.NewRecorder()
		h.Handler().ServeHTTP(res, httptest.NewRequestWithContext(ctx, method, "/api/templates/linux", body))
		if res.Code != http.StatusOK {
			t.Fatal(res.Body.String())
		}
		return res.Body.String()
	}
	request("PUT", strings.NewReader(`name: 开发配置
machines:
  - role: api
    kind: container
    image: new
    env:
      MODE: test
    init: echo "$MODE"
    ready: "127.0.0.1:9000"
    publish: [9000]
`))
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = open()
	if raw := request("GET", nil); !strings.Contains(raw, "MODE: test") || !strings.Contains(raw, "127.0.0.1:9000") {
		t.Fatal(raw)
	}
	e, err := h.Acquire(Create{Name: "第一次", Template: "linux"}, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	request("DELETE", nil)
	env, err := h.get(e.ID)
	if err != nil || env.Machines[0].Image != "new" || h.listTemplates()[0].Machines[0].Image != "old" {
		t.Fatalf("模板恢复影响原有环境 %+v %v", env, err)
	}
}
