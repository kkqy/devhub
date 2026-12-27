package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type consoleSession struct {
	mu      sync.Mutex
	key     string
	owner   string
	expires time.Time
}

func (h *Hub) checkSessions() {
	h.sessions.Range(func(id, raw any) bool {
		session := raw.(*consoleSession)
		if session.mu.TryLock() {
			if time.Now().After(session.expires) {
				h.sessions.CompareAndDelete(id, session)
			}
			session.mu.Unlock()
		}
		return true
	})
}
func (h *Hub) desktopRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/machines/{id}/console/{op}", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		m, _, err := h.resolve(ctx, r.PathValue("id"))
		if err != nil {
			send(w, nil, err)
			return
		}
		if m.Kind != "vm" || m.State != "running" {
			send(w, nil, errors.New("请先启动虚拟机"))
			return
		}
		op := r.PathValue("op")
		if op == "frame" && r.Method != "GET" || op != "frame" && r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		raw, _ := h.sessions.LoadOrStore(m.ID, &consoleSession{})
		sess := raw.(*consoleSession)
		sess.mu.Lock()
		defer sess.mu.Unlock()
		active := time.Now().Before(sess.expires)
		if op == "open" {
			if active {
				send(w, nil, busyDesktop)
				return
			}
			sess.key, sess.owner, sess.expires = rand.Text(), actor(ctx).Name, time.Now().Add(time.Minute)
			write(w, 200, map[string]string{"session": sess.key})
			return
		}
		if !active || sess.key != r.Header.Get("X-DevHub-Console") || sess.owner != actor(ctx).Name {
			send(w, nil, errors.New("桌面会话已结束，请重新进入"))
			return
		}
		sess.expires = time.Now().Add(time.Minute)
		switch op {
		case "close":
			sess.expires = time.Time{}
			write(w, 200, struct{}{})
		case "frame":
			var buf bytes.Buffer
			if err = h.node(m.Node).Request(ctx, m.ID, "console_frame", "", nil, &buf); err != nil {
				send(w, nil, err)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(buf.Bytes())
		case "input":
			err = h.node(m.Node).Request(ctx, m.ID, "console_input", "", r.Body, io.Discard)
			send(w, struct{}{}, err)
		default:
			http.NotFound(w, r)
		}
	})
}

func (h *Hub) desktopTools(s *mcp.Server) {
	type operation struct {
		Machine      string `json:"machine"`
		Action       string `json:"action"`
		Text         string `json:"text,omitempty"`
		Handle       int64  `json:"handle,omitzero"`
		Title        string `json:"title,omitempty"`
		X            int    `json:"x,omitzero"`
		Y            int    `json:"y,omitzero"`
		Width        int    `json:"width,omitzero"`
		Height       int    `json:"height,omitzero"`
		Timeout      int    `json:"timeout_seconds,omitzero"`
		Name         string `json:"name,omitempty"`
		AutomationID string `json:"automation_id,omitempty"`
		ControlType  string `json:"control_type,omitempty"`
		Limit        int    `json:"limit,omitzero"`
	}
	for op, desc := range map[string]string{
		"window":    "Windows 顶层窗口，list 列出窗口，wait 按标题子串 title 或 handle 等待，activate 激活，move 用 x、y、width、height 移动或缩放。操作需要 handle。",
		"clipboard": "Windows 剪贴板，get 读取文本，set 写入 text。",
		"display":   "Windows 主屏分辨率，get 查询，set 按 width、height 切换。",
		"ui":        "Windows UI Automation。先用 window 取得 handle，list 列出控件。按 name、automation_id 或 control_type 精确匹配后 invoke、focus、select、toggle 或 set_value。写入值填 text。",
	} {
		tool(s, op, desc, func(ctx context.Context, in operation) (any, error) { return h.invoke(ctx, in.Machine, op, in) })
	}
	type capture struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
	}
	tool(s, "screenshot_save", "将 Windows 主屏截图保存到来宾新 PNG 文件，适合与日志一起收集。", func(ctx context.Context, in capture) (any, error) { return h.invoke(ctx, in.Machine, "capture", in) })
}
