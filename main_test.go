package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"devhub/internal/hub"
)

func TestTokenAndReadOnlyScope(t *testing.T) {
	backend, err := hub.Demo(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { backend.Close() })
	api := public(backend.Handler(), "测试令牌")
	call := func(method, path, body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp := httptest.NewRecorder()
		api.ServeHTTP(resp, req)
		return resp
	}
	for _, path := range []string{"/api/state", "/mcp", "/api/machines/unknown/stop"} {
		for _, key := range []string{"", "错误令牌"} {
			if got := call(http.MethodPost, path, "{}", key).Code; got != http.StatusUnauthorized {
				t.Errorf("%s 越过令牌校验，状态 %d", path, got)
			}
		}
	}
	resp := call("GET", "/api/state", "", "测试令牌")
	var state hub.State
	if err := json.Unmarshal(resp.Body.Bytes(), &state); err != nil || !state.Auth {
		t.Fatalf("读取资源失败，%v", err)
	}
	if got := call("GET", "/api/images/jobs/example/credentials", "", "").Code; got != http.StatusUnauthorized {
		t.Fatalf("未登录也能请求镜像账号，状态 %d", got)
	}
	images := call("POST", "/mcp", `{"id":2,"jsonrpc":"2.0","method":"tools/call","params":{"name":"vm_images","arguments":{}}}`, "测试令牌")
	if !strings.Contains(images.Body.String(), "windows-11.qcow2") || strings.Contains(images.Body.String(), ".iso") {
		t.Fatalf("MCP 应仅列出可用的虚拟机基盘，%s", images.Body)
	}
	foreign := ""
	for _, m := range state.Machines {
		if !m.Managed {
			foreign = m.ID
			break
		}
	}
	if foreign == "" {
		t.Fatal("外部容器应当可见")
	}
	for _, op := range []string{"delete", "start", "stop", "pause", "restart", "unpause"} {
		r := call("POST", "/api/machines/"+foreign+"/"+op, "", "测试令牌")
		if r.Code < 400 || !strings.Contains(r.Body.String(), "DevHub") {
			t.Fatalf("外部容器操作 %s 未拒绝，%s", op, r.Body)
		}
	}
	r := call("POST", "/mcp", `{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"name":"machine_action","arguments":{"machine":"`+foreign+`","action":"delete"}}}`, "测试令牌")
	if !strings.Contains(r.Body.String(), `"isError":true`) || !strings.Contains(r.Body.String(), "DevHub") {
		t.Fatal(r.Body.String())
	}
	if resp := call("GET", "/", "", ""); resp.Code != 200 || !strings.Contains(resp.Body.String(), "DevHub") {
		t.Fatal("未登录时应能加载登录页")
	}
}

func TestAnonymousHTTP(t *testing.T) {
	handler := public(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-DevHub-Auth") != "" {
			t.Error("客户端不能伪造登录状态")
		}
		w.WriteHeader(204)
	}), "")
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/api/state", nil)
	req.Header.Set("X-DevHub-Auth", "enabled")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 204 {
		t.Fatal(res.Code)
	}
}
