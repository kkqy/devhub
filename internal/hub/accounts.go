package hub

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

type projectAccount struct {
	Identity
	Digest  [32]byte `json:"digest"`
	fromEnv bool
}

func (u Identity) validateProject(admin string) error {
	if strings.TrimSpace(u.Name) == "" || u.Name == admin || u.Name == "." || u.Name == ".." || strings.Contains(u.Name, "/") {
		return errors.New("账号名不能留空、与管理员重名、包含斜杠或只写 . 和 ..")
	}
	if !slices.Contains([]string{"agent", "operator", "viewer"}, u.Role) {
		return errors.New("项目账号只能是 Agent、项目运维或只读角色")
	}
	if strings.TrimSpace(u.Project) == "" {
		return errors.New("请填写所属项目")
	}
	return nil
}

type accessControl struct {
	admin           Identity
	password, token string
	anonymous       bool
	sessions        sync.Map
	mu              sync.RWMutex
	users           map[string]projectAccount
}

// 在运行服务处统一校验 API 和 MCP。入口无需持有账号、密码或数据库。
func (h *Hub) SecureHandler() (http.Handler, error) {
	name, password := strings.TrimSpace(os.Getenv("DEVHUB_ADMIN_USERNAME")), os.Getenv("DEVHUB_ADMIN_PASSWORD")
	if (name == "") != (password == "") {
		return nil, errors.New("请同时设置 DEVHUB_ADMIN_USERNAME 和 DEVHUB_ADMIN_PASSWORD")
	}
	a := &accessControl{
		admin:    Identity{Name: cmp.Or(name, "admin"), Role: "admin"},
		password: password,
		token:    os.Getenv("DEVHUB_TOKEN"),
		users:    map[string]projectAccount{},
	}
	var initial []struct {
		Identity
		Token string `json:"token"`
	}
	if raw := os.Getenv("DEVHUB_ACCOUNTS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &initial); err != nil {
			return nil, errors.New("DEVHUB_ACCOUNTS 需要 JSON 数组")
		}
	}
	for _, item := range initial {
		if _, found := a.users[item.Name]; found || strings.TrimSpace(item.Token) == "" {
			return nil, errors.New("项目账号名称重复或访问令牌为空")
		}
		a.users[item.Name] = projectAccount{Identity: item.Identity, Digest: sha256.Sum256([]byte(item.Token)), fromEnv: true}
	}
	saved, err := overrides[projectAccount](h.db, "account")
	if err != nil {
		return nil, err
	}
	for key, user := range saved {
		if user == nil {
			delete(a.users, key)
		} else {
			a.users[key] = *user
		}
	}
	keys := map[[32]byte]bool{sha256.Sum256([]byte(a.token)): true}
	for _, u := range a.users {
		if err := u.validateProject(a.admin.Name); err != nil {
			return nil, fmt.Errorf("账号 %s，%w", u.Name, err)
		}
		if keys[u.Digest] {
			return nil, errors.New("访问令牌不能重复")
		}
		keys[u.Digest] = true
	}
	// 演示模式可直接预览。旧部署仍可通过原有管理员令牌或项目令牌访问。
	a.anonymous = h.demo && a.password == "" && a.token == "" && len(initial) == 0
	if !h.demo && a.password == "" && a.token == "" && len(a.users) == 0 {
		return nil, errors.New("请通过 DEVHUB_ADMIN_USERNAME 和 DEVHUB_ADMIN_PASSWORD 配置管理员")
	}

	api := h.routes()
	api.HandleFunc("GET /api/settings/accounts", a.list)
	for _, route := range []string{"POST /api/settings/accounts", "PATCH /api/settings/accounts/{name}", "DELETE /api/settings/accounts/{name}"} {
		api.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			result, err := a.change(h, r)
			send(w, result, err)
		})
	}
	private := authorize(api)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		r.Header.Del("Authorization")
		if !strings.EqualFold(scheme, "Bearer") {
			key = ""
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/session" {
			var credentials struct{ Username, Password string }
			if a.password == "" || json.NewDecoder(r.Body).Decode(&credentials) != nil || credentials.Username != a.admin.Name ||
				subtle.ConstantTimeCompare([]byte(credentials.Password), []byte(a.password)) != 1 {
				write(w, 401, map[string]string{"error": "管理员用户名或密码不正确"})
				return
			}
			session := rand.Text()
			a.sessions.Store(session, struct{}{})
			write(w, 200, map[string]string{"token": session})
			return
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/api/session" {
			a.sessions.Delete(key)
			write(w, 200, map[string]bool{"password_login": a.password != ""})
			return
		}
		if !a.anonymous || key != "" {
			u, ok := a.authenticate(key)
			if !ok {
				w.Header().Set("WWW-Authenticate", "Bearer")
				write(w, 401, map[string]any{"error": "请输入有效的访问令牌", "password_login": a.password != ""})
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), identityKey{}, u))
		}
		private.ServeHTTP(w, r)
	}), nil
}

func (a *accessControl) authenticate(key string) (Identity, bool) {
	if key == "" {
		return Identity{}, false
	}
	if _, ok := a.sessions.Load(key); ok || subtle.ConstantTimeCompare([]byte(key), []byte(a.token)) == 1 {
		return a.admin, true
	}
	digest := sha256.Sum256([]byte(key))
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, u := range a.users {
		if subtle.ConstantTimeCompare(digest[:], u.Digest[:]) == 1 {
			return u.Identity, true
		}
	}
	return Identity{}, false
}

func (a *accessControl) list(w http.ResponseWriter, r *http.Request) {
	type userView struct {
		Identity
		FromEnv bool `json:"from_env"`
	}
	a.mu.RLock()
	list := make([]userView, 0, len(a.users))
	for _, name := range slices.Sorted(maps.Keys(a.users)) {
		u := a.users[name]
		list = append(list, userView{u.Identity, u.fromEnv})
	}
	a.mu.RUnlock()
	write(w, 200, map[string]any{"admin": a.admin.Name, "password_login": a.password != "", "admin_token": a.token != "", "accounts": list})
}

func (a *accessControl) change(h *Hub, r *http.Request) (map[string]string, error) {
	var in struct {
		Identity
		Rotate bool `json:"rotate"`
	}
	if r.Method != http.MethodDelete && json.NewDecoder(r.Body).Decode(&in) != nil {
		return nil, errors.New("请填写项目账号")
	}
	name := r.PathValue("name")
	create := r.Method == http.MethodPost
	if create {
		name = strings.TrimSpace(in.Name)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	u, found := a.users[name]
	if create && found {
		return nil, errors.New("账号名称已存在")
	}
	if !create && !found {
		return nil, errors.New("找不到项目账号")
	}
	action := "更新项目账号"
	result := map[string]string{"name": name}
	if r.Method == http.MethodDelete {
		if err := h.savePreference(r.Context(), "account", name, nil); err != nil {
			return nil, err
		}
		delete(a.users, name)
		action = "删除项目账号"
	} else {
		u.Name = name
		if create || in.Role != "" {
			u.Role = in.Role
		}
		if create || in.Project != "" {
			u.Project = strings.TrimSpace(in.Project)
		}
		if err := u.validateProject(a.admin.Name); err != nil {
			return nil, err
		}
		if create || in.Rotate {
			token := rand.Text()
			u.Digest = sha256.Sum256([]byte(token))
			result["token"] = token
			action = "重置项目令牌"
			if create {
				action = "添加项目账号"
			}
		}
		u.fromEnv = false
		if err := h.savePreference(r.Context(), "account", name, u); err != nil {
			return nil, err
		}
		a.users[name] = u
	}
	h.record(Event{At: time.Now(), Name: name, Source: actor(r.Context()).Name, Action: action})
	return result, nil
}
