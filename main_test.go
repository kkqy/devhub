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
	t.Setenv("DEVHUB_TOKEN", "测试令牌")
	protected, err := backend.SecureHandler()
	if err != nil {
		t.Fatal(err)
	}
	api := public(protected)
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
	}))
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/api/state", nil)
	req.Header.Set("X-DevHub-Auth", "enabled")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 204 {
		t.Fatal(res.Code)
	}
}

func TestScopedAccessHTTPAndMCP(t *testing.T) {
	h, err := hub.Demo(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	t.Setenv("DEVHUB_ACCOUNTS", `[
      {"name":"甲","role":"agent","project":"订单","token":"a"},
      {"name":"乙","role":"agent","project":"订单","token":"b"},
      {"name":"丙","role":"operator","project":"订单","token":"c"},
      {"name":"丁","role":"viewer","project":"订单","token":"d"},
      {"name":"戊","role":"operator","project":"支付","token":"e"}
    ]`)
	protected, err := h.SecureHandler()
	if err != nil {
		t.Fatal(err)
	}
	api := public(protected)
	call := func(key, path, body string) *httptest.ResponseRecorder {
		method := "POST"
		if body == "" {
			method = "GET"
		} else if strings.HasSuffix(path, "/settings") {
			method = "PATCH"
		}
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-DevHub-Identity", `{"name":"伪造的管理员","role":"admin"}`)
		out := httptest.NewRecorder()
		api.ServeHTTP(out, r)
		return out
	}
	got := call("a", "/api/environments", `{"name":"甲的环境","machines":[{"kind":"container","image":"ubuntu","role":"server","env":{"PRIVATE_VALUE":"仅操作者可见"},"init":"echo 初始化命令内容"}]}`)
	var env hub.Environment
	if err = json.Unmarshal(got.Body.Bytes(), &env); err != nil || env.Owner != "甲" || env.Project != "订单" {
		t.Fatal(got.Body.String())
	}
	view := call("d", "/api/state", "").Body.String()
	if strings.Contains(view, "仅操作者可见") || strings.Contains(view, "初始化命令内容") || !strings.Contains(view, env.ID) {
		t.Fatal("只读状态未隐藏启动参数")
	}
	hstate := call("b", "/api/state", "")
	if strings.Contains(hstate.Body.String(), env.ID) || strings.Contains(hstate.Body.String(), "甲的环境") {
		t.Fatal("同项目其他 Agent 可见不属于自己的任务")
	}
	for _, key := range []string{"b", "e", "d"} {
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"env_release","arguments":{"environment":"` + env.ID + `"}}}`
		if result := call(key, "/mcp", body); !strings.Contains(result.Body.String(), `"isError":true`) || !strings.Contains(result.Body.String(), `"code":"forbidden"`) {
			t.Fatal("MCP 越权", key, result.Body.String())
		}
		if result := call(key, "/api/environments/"+env.ID+"/release", "{}"); result.Code != 403 {
			t.Fatal("管理接口越权", key, result.Code)
		}
		if result := call(key, "/api/images/jobs/no/credentials", ""); result.Code != 403 {
			t.Fatal("可以请求测试账号", key)
		}
	}
	for _, key := range []string{"a", "c", "d"} {
		for _, body := range []string{"", `{"reserve_mib":0}`} {
			if result := call(key, "/api/nodes/local/settings", body); result.Code != 403 {
				t.Fatal("非管理员可以访问调度设置", key, result.Code)
			}
		}
		result := call(key, "/mcp", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"env_list","arguments":{}}}`)
		if !strings.Contains(result.Body.String(), env.ID) || strings.Contains(result.Body.String(), "客户端兼容测试") {
			t.Fatal("MCP 范围异常", key, result.Body.String())
		}
	}
}
