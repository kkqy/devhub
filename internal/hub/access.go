package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// 网关核对令牌后只向本地运行服务传递身份，令牌永远不写入任务记录。
type Identity struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Project string `json:"project,omitempty"`
}

type Account struct {
	Identity
	Token string `json:"token"`
}

const IdentityHeader = "X-DevHub-Identity"

func Accounts(master, raw string) ([]Account, error) {
	var list []Account
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, errors.New("DEVHUB_ACCOUNTS 需要 JSON 数组")
		}
	}
	if master != "" {
		list = append(list, Account{Identity: Identity{Name: "admin", Role: "admin"}, Token: master})
	}
	names, keys := map[string]bool{}, map[string]bool{}
	for _, a := range list {
		if strings.TrimSpace(a.Name) == "" || names[a.Name] || strings.TrimSpace(a.Token) == "" || keys[a.Token] {
			return nil, errors.New("账号名称和访问令牌不能为空或重复")
		}
		names[a.Name], keys[a.Token] = true, true
		switch a.Role {
		case "admin":
		case "operator", "viewer", "agent":
			if strings.TrimSpace(a.Project) == "" {
				return nil, fmt.Errorf("请为账号 %s 指定项目", a.Name)
			}
		default:
			return nil, errors.New("角色需要填写 admin、operator、viewer 或 agent")
		}
	}
	return list, nil
}

func Authenticate(r *http.Request, accounts []Account) bool {
	r.Header.Del(IdentityHeader)
	r.Header.Del("X-DevHub-Auth")
	scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	r.Header.Del("Authorization")
	if len(accounts) == 0 {
		return true
	}
	if !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	for _, a := range accounts {
		if subtle.ConstantTimeCompare([]byte(key), []byte(a.Token)) == 1 {
			b, _ := json.Marshal(a.Identity)
			r.Header.Set(IdentityHeader, url.QueryEscape(string(b)))
			r.Header.Set("X-DevHub-Auth", "enabled")
			return true
		}
	}
	return false
}

type identityKey struct{}

func actor(ctx context.Context) Identity {
	if u, ok := ctx.Value(identityKey{}).(Identity); ok {
		return u
	}
	return Identity{Name: "admin", Role: "admin"}
}
func (u Identity) admin() bool { return u.Role == "admin" }
func (u Identity) sees(e Environment) bool {
	return u.admin() || (e.Project == u.Project && (u.Role != "agent" || e.Owner == u.Name))
}
func (u Identity) canUse(e Environment) bool { return u.Role != "viewer" && u.sees(e) }

var denied = errors.New("当前账号无权操作该资源")

func authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-DevHub-Auth") == "enabled" && r.Header.Get(IdentityHeader) == "" {
			send(w, nil, denied)
			return
		}
		if raw := r.Header.Get(IdentityHeader); raw != "" {
			var u Identity
			b, err := url.QueryUnescape(raw)
			if err != nil || json.Unmarshal([]byte(b), &u) != nil || u.Name == "" || u.Role == "" {
				send(w, nil, denied)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), identityKey{}, u))
		}
		u := actor(r.Context())
		if !u.admin() && (strings.HasPrefix(r.URL.Path, "/api/images/") || strings.HasPrefix(r.URL.Path, "/api/templates/") ||
			(u.Role == "viewer" && r.URL.Path != "/mcp" && (r.Method != http.MethodGet || !slices.Contains([]string{"/api/state", "/api/images", "/api/resources", "/api/snapshots"}, r.URL.Path)))) {
			send(w, nil, denied)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Hub) permitted(ctx context.Context, id string, write bool) (Environment, error) {
	e, err := h.get(id)
	if err != nil {
		return e, err
	}
	user := actor(ctx)
	if !user.sees(e) || (write && !user.canUse(e)) {
		return Environment{}, denied
	}
	return e, nil
}

func visibleImages(user Identity, list ImageList) ImageList {
	if user.admin() {
		return list
	}
	list.Jobs = nil
	list.Media = nil
	for i := range list.Disks {
		list.Disks[i].Refs = nil
		list.Disks[i].Job = ""
	}
	return list
}

// 只读视图无需启动脚本、命令行或环境变量。保留角色、网络、镜像与资源规格。
func (s *Spec) hideCommands() {
	s.Init, s.Command, s.Env = "", nil, nil
}

func (u Identity) environmentView(e Environment) Environment {
	e.Upcoming = nil
	if u.Role == "viewer" {
		// 初始化失败时详细错误可能含有命令输出，查看者只需了解状态。
		if e.Problem != "" {
			e.Problem = "操作失败，请联系项目操作员查看详情"
		}
		e.Machines = slices.Clone(e.Machines)
		for i := range e.Machines {
			e.Machines[i].hideCommands()
		}
	}
	return e
}

func (h *Hub) templateView(u Identity) []Template {
	items := h.listTemplates()
	if u.admin() {
		return items
	}
	items = slices.Clone(items)
	for i, t := range items {
		ms := slices.Clone(t.Machines)
		for j := range ms {
			ms[j].hideCommands()
		}
		items[i].Machines = ms
	}
	return items
}
