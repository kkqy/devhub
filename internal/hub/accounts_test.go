package hub

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminAndProjectTokens(t *testing.T) {
	t.Setenv("DEVHUB_TOKEN", "")
	t.Setenv("DEVHUB_ADMIN_USERNAME", "maintainer")
	t.Setenv("DEVHUB_ADMIN_PASSWORD", "")
	t.Setenv("DEVHUB_ACCOUNTS", `[{"name":"preset","token":"legacy","role":"viewer","project":"qa"}]`)
	db := filepath.Join(t.TempDir(), "devhub.db")
	h := testPool(t, &demoEngine{}, db)
	if _, err := h.SecureHandler(); err == nil {
		t.Fatal("只提供用户名时应提示填写管理员密码")
	}
	t.Setenv("DEVHUB_ADMIN_PASSWORD", "admin-test")
	api, err := h.SecureHandler()
	if err != nil {
		t.Fatal(err)
	}
	readToken := func(body string) string {
		t.Helper()
		var v struct{ Token string }
		if json.Unmarshal([]byte(body), &v) != nil || v.Token == "" {
			t.Fatal("缺少新令牌")
		}
		return v.Token
	}
	const path = "/api/settings/accounts"
	const credentials = `{"username":"maintainer","password":"admin-test"}`
	login := func() string {
		return readToken(settingsCall(t, api, "", "POST", "/api/session", credentials, 200))
	}
	settingsCall(t, api, "", "GET", path, "", 401)
	settingsCall(t, api, "", "POST", "/api/session", `{"username":"maintainer","password":"wrong"}`, 401)
	admin := login()
	settingsCall(t, api, admin, "POST", path, `{"name":"another","role":"admin","project":"qa"}`, 400)
	settingsCall(t, api, admin, "POST", path, `{"name":"maintainer","role":"agent","project":"qa"}`, 400)
	user := readToken(settingsCall(t, api, admin, "POST", path, `{"name":"bot","role":"agent","project":"qa"}`, 200))
	settingsCall(t, api, admin, "PATCH", path+"/bot", `{"role":"admin"}`, 400)
	settingsCall(t, api, user, "GET", path, "", 403)
	settingsCall(t, api, user, "POST", "/api/settings/nodes", "{}", 403)
	settingsCall(t, api, user, "PATCH", path+"/bot", `{"role":"operator"}`, 403)
	settingsCall(t, api, admin, "PATCH", path+"/bot", `{"role":"operator","project":"shop"}`, 200)
	var state State
	raw := settingsCall(t, api, user, "GET", "/api/state", "", 200)
	if json.Unmarshal([]byte(raw), &state) != nil || state.User != (Identity{"bot", "operator", "shop"}) {
		t.Fatal("项目或角色变更没有立即生效")
	}
	rotated := readToken(settingsCall(t, api, admin, "PATCH", path+"/bot", `{"rotate":true}`, 200))
	list := settingsCall(t, api, admin, "GET", path, "", 200)
	var saved string
	if err := h.db.QueryRow("SELECT body FROM preferences WHERE kind='account' AND name='bot'").Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(saved, rotated) || strings.Contains(list, rotated) || strings.Contains(list, "digest") || strings.Contains(list, "legacy") {
		t.Fatal("账号列表或数据库包含令牌明文，或列表包含令牌摘要")
	}
	const mcp = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"env_list","arguments":{}}}`
	settingsCall(t, api, user, "POST", "/mcp", mcp, 401)
	settingsCall(t, api, rotated, "POST", "/mcp", mcp, 200)
	settingsCall(t, api, admin, "DELETE", path+"/preset", "", 200)
	settingsCall(t, api, admin, "DELETE", "/api/session", "", 200)
	settingsCall(t, api, admin, "GET", path, "", 401)

	// 会话只在本次运行有效，项目令牌及已删除的预置账号状态跨重启保留。
	admin = login()
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = testPool(t, &demoEngine{}, db)
	api, err = h.SecureHandler()
	if err != nil {
		t.Fatal(err)
	}
	settingsCall(t, api, admin, "GET", path, "", 401)
	settingsCall(t, api, "legacy", "GET", "/api/state", "", 401)
	settingsCall(t, api, rotated, "GET", "/api/state", "", 200)
	settingsCall(t, api, login(), "DELETE", path+"/bot", "", 200)
	settingsCall(t, api, rotated, "GET", "/api/state", "", 401)
}
