package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ReadyRequest struct {
	Environment string `json:"environment"`
	Timeout     int    `json:"timeout_seconds,omitzero"`
	Desktop     bool   `json:"desktop,omitzero" jsonschema:"Windows 还需能截取主屏幕"`
}

type ReadyResult struct {
	Ready  bool   `json:"ready"`
	Phase  string `json:"phase"`
	Reason string `json:"reason,omitempty"`
	Code   string `json:"code,omitempty"`
}

func (h *Hub) initialize(ctx context.Context, e Environment, a Allocation) error {
	n := h.node(e.Node)
	ctx, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	tick := time.Tick(2 * time.Second)
	for {
		ms, err := n.List(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(ms, func(m Instance) bool { return m.ID == a.ID })
		if i < 0 || ms[i].State != "running" {
			return errors.New("机器已退出")
		}
		if ms[i].Health == "healthy" {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
		}
	}
	b, _ := json.Marshal(commandInput{Command: a.Init, Timeout: 600})
	var out bytes.Buffer
	if err := n.Request(ctx, a.ID, "exec", "", bytes.NewReader(b), &out); err != nil {
		return err
	}
	var result struct {
		Exit   int `json:"exit_code"`
		Output string
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return err
	}
	if result.Exit != 0 {
		return fmt.Errorf("退出码 %d，%.500s", result.Exit, result.Output)
	}
	return nil
}

func (h *Hub) probe(ctx context.Context, e Environment) string {
	n := h.node(e.Node)
	if n == nil {
		return "宿主机未配置"
	}
	ms, err := n.List(ctx)
	if err != nil {
		return err.Error()
	}
	var client string
	for _, a := range e.Machines {
		i := slices.IndexFunc(ms, func(m Instance) bool { _, ok := owner(m, e); return ok && m.ID == a.ID })
		if i < 0 {
			return a.Role + " 资源缺失"
		}
		m := ms[i]
		if m.State != "running" {
			return a.Role + " 未运行"
		}
		if !a.Native {
			if m.Health != "healthy" {
				return a.Role + " 的 Worker 尚未连接"
			}
			if client == "" || a.Kind == "container" {
				client = m.ID
			}
		} else if m.Health != "" && m.Health != "healthy" {
			return a.Role + " 的健康检查未通过"
		}
	}
	if h.demo {
		return ""
	}
	for _, a := range e.Machines {
		if a.Ready == "" {
			continue
		}
		target, addr := a.ID, a.Ready
		if a.Native {
			if client == "" {
				return "检测原生服务需要同环境的 Worker"
			}
			target = client
			host, port, _ := net.SplitHostPort(addr)
			if host == "localhost" || host == "127.0.0.1" || host == "" {
				host = a.Role
			}
			for _, m := range ms {
				if m.ID == a.ID && host == a.Role && m.IP != "" {
					host = m.IP
				}
			}
			addr = net.JoinHostPort(host, port)
		}
		b, _ := json.Marshal(map[string]string{"address": addr})
		if err = n.Request(ctx, target, "network_check", "", bytes.NewReader(b), io.Discard); err != nil {
			return a.Role + " 的服务还未就绪，" + err.Error()
		}
	}
	return ""
}
func (h *Hub) wait(ctx context.Context, r ReadyRequest) (ReadyResult, error) {
	if r.Timeout < 0 || r.Timeout > 86400 {
		return ReadyResult{}, errors.New("等待时间范围为 0 到 86400 秒")
	}
	var result ReadyResult
	if r.Timeout > 0 {
		limit, cancel := context.WithTimeout(ctx, time.Duration(r.Timeout)*time.Second)
		defer cancel()
		ctx = limit
	}
	tick := time.Tick(1500 * time.Millisecond)
	for {
		e, err := h.permitted(ctx, r.Environment, true)
		if err != nil {
			return result, err
		}
		result = ReadyResult{Phase: e.Phase, Reason: e.QueueReason, Code: "pending"}
		switch e.Phase {
		case "failed", "expired", "cancelled":
			result.Reason, result.Code = e.Problem, e.Phase
			return result, nil
		case "active":
			result.Reason = h.probe(ctx, e)
			if r.Desktop && result.Reason == "" && !h.demo {
				for _, a := range e.Machines {
					if a.OS == "windows" {
						if err = h.node(e.Node).Request(ctx, a.ID, "screenshot", "", nil, io.Discard); err != nil {
							result.Reason = a.Role + " 桌面尚未就绪"
							break
						}
					}
				}
			}
			if result.Reason == "" {
				result.Ready, result.Code = true, ""
				return result, nil
			}
		}
		if r.Timeout == 0 {
			return result, nil
		}
		select {
		case <-ctx.Done():
			result.Code = "timeout"
			return result, nil
		case <-tick:
		}
	}
}

func (h *Hub) workflowTools(s *mcp.Server) {
	tool(s, "machine_usage", "按需统计机器 CPU、内存、流量、近期趋势和 Docker 可写层逻辑字节数（不含数据卷）。", func(ctx context.Context, in target) (any, error) { return h.usage(ctx, in.Machine) })
	tool(s, "host_resources", "查询各宿主机的可分配内存、虚拟机配额与排队数量。内存单位 MiB。", func(ctx context.Context, _ struct{}) (any, error) {
		rows, err := h.resources(ctx)
		return map[string]any{"nodes": rows}, err
	})
	tool(s, "env_renew", "从现在起重算环境租约。pinned 可固定或取消固定，续租不会自动启动已停止的机器。", func(ctx context.Context, in Lease) (any, error) { return h.renew(ctx, in) })
	tool(s, "env_wait", "等待全部 Worker、原生服务健康检查和模板中指定的应用 TCP 端口。默认立即检查，超时返回原因。", func(ctx context.Context, r ReadyRequest) (any, error) { return h.wait(ctx, r) })
	type batch struct {
		Commands []commandInput `json:"commands"`
		Continue bool           `json:"continue_on_error,omitzero"`
	}
	tool(s, "exec_batch", "按顺序执行多条命令，返回每步结果。默认遇到失败或非零退出码即停止。", func(ctx context.Context, in batch) (any, error) {
		if len(in.Commands) == 0 {
			return nil, errors.New("请输入要执行的命令")
		}
		var results []any
		for _, c := range in.Commands {
			out, err := h.invoke(ctx, c.Machine, "exec", c)
			var exit struct {
				Exit int `json:"exit_code"`
			}
			if err == nil {
				err = json.Unmarshal(out.(json.RawMessage), &exit)
			}
			if err != nil {
				out = problem(err)
			}
			results = append(results, out)
			if !in.Continue && (err != nil || exit.Exit != 0) {
				break
			}
		}
		return map[string]any{"results": results}, nil
	})
	h.fileTools(s)
	h.desktopTools(s)
}

func (h *Hub) workflowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/machines/{id}/usage", func(w http.ResponseWriter, r *http.Request) {
		m, err := h.usage(r.Context(), r.PathValue("id"))
		send(w, m, err)
	})
	mux.HandleFunc("GET /api/resources", func(w http.ResponseWriter, r *http.Request) {
		rows, err := h.resources(r.Context())
		send(w, rows, err)
	})
	mux.HandleFunc("POST /api/environments/{id}/renew", func(w http.ResponseWriter, r *http.Request) {
		var in Lease
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		in.Environment = r.PathValue("id")
		e, err := h.renew(r.Context(), in)
		send(w, e, err)
	})
	mux.HandleFunc("GET /api/environments/{id}/ready", func(w http.ResponseWriter, r *http.Request) {
		result, err := h.wait(r.Context(), ReadyRequest{Environment: r.PathValue("id"), Desktop: r.URL.Query().Get("desktop") == "true"})
		send(w, result, err)
	})
	mux.HandleFunc("POST /api/machines/{id}/invoke/{op}", func(w http.ResponseWriter, r *http.Request) {
		op := r.PathValue("op")
		if !slices.Contains([]string{"exec", "file_list", "file_mkdir", "file_move", "file_delete", "workspace_diff", "workspace_sync", "mouse", "keyboard", "type_text", "clipboard", "window", "ui", "display", "network_check", "version", "process_start", "process_read", "process_stop"}, op) {
			send(w, nil, errors.New("不支持的操作"))
			return
		}
		var result bytes.Buffer
		err := h.Request(r.Context(), r.PathValue("id"), op, "", r.Body, &result)
		send(w, json.RawMessage(result.Bytes()), err)
	})
	h.fileRoutes(mux)
	h.desktopRoutes(mux)
}
