package hub

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// HTTP 与 MCP 共用请求上下文里的身份，令牌不写入任务记录。
type Identity struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Project string `json:"project,omitempty"`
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
		u := actor(r.Context())
		path := r.URL.Path
		adminOnly := strings.HasPrefix(path, "/api/settings/") || strings.HasPrefix(path, "/api/images/") || strings.HasPrefix(path, "/api/templates/")
		readOnly := r.Method == http.MethodGet && slices.Contains([]string{"/api/state", "/api/images", "/api/resources", "/api/snapshots"}, path)
		if (!u.admin() && adminOnly) || (u.Role == "viewer" && path != "/mcp" && !readOnly) {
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
