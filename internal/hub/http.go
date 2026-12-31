package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

var (
	missingEnv     = errors.New("未找到环境，可能已释放")
	busyEnv        = errors.New("环境正在变更，请等待操作结束")
	busyDesktop    = errors.New("该桌面正在由 Web 操作者接管，请稍后再试")
	missingMachine = errors.New("只能操作属于当前账号的 DevHub 机器，请核对环境和机器标识")
	stoppedMachine = errors.New("请先启动机器")
	noWorker       = errors.New("该服务使用镜像原有的启动程序，不包含 DevHub Worker")
)

type shortageError string

func (err shortageError) Error() string { return string(err) }

// HTTP 和 MCP 共享错误码，Agent 可据此决定是调整参数还是等待当前操作完成。
func problem(err error) map[string]string {
	var shortage shortageError
	code := "invalid_request"
	switch {
	case errors.Is(err, denied):
		code = "forbidden"
	case errors.Is(err, missingEnv):
		code = "environment_not_found"
	case errors.Is(err, missingMachine):
		code = "machine_not_found"
	case errors.Is(err, stoppedMachine):
		code = "machine_stopped"
	case errors.Is(err, noWorker):
		code = "worker_unavailable"
	case errors.Is(err, busyEnv):
		code = "environment_busy"
	case errors.Is(err, busyDesktop):
		code = "desktop_busy"
	// 跨 Docker Engine 传递的 Worker 错误只有标准错误文本。
	case errors.Is(err, context.Canceled), err.Error() == context.Canceled.Error():
		code = "cancelled"
	case errors.Is(err, context.DeadlineExceeded), err.Error() == context.DeadlineExceeded.Error(),
		err.Error() == "等待桌面操作超时", err.Error() == "等待日志超时":
		code = "timeout"
	case errors.As(err, &shortage):
		code = "insufficient_resources"
	}
	return map[string]string{"code": code, "error": err.Error()}
}

func send(w http.ResponseWriter, data any, err error) {
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, denied) {
			status = http.StatusForbidden
		}
		write(w, status, problem(err))
		return
	}
	write(w, http.StatusOK, data)
}

func (h *Hub) Handler() http.Handler { return authorize(h.routes()) }

func (h *Hub) routes() *http.ServeMux {
	mux := http.NewServeMux()
	h.imageRoutes(mux)
	h.catalogRoutes(mux)
	h.nodeRoutes(mux)
	h.workflowRoutes(mux)
	mux.HandleFunc("GET /api/nodes/{node}/settings", h.nodeSettings)
	mux.HandleFunc("PATCH /api/nodes/{node}/settings", h.nodeSettings)
	h.snapshotRoutes(mux)
	mux.Handle("/mcp", h.mcpHandler())
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		state, err := h.State(r.Context())
		_, state.Auth = r.Context().Value(identityKey{}).(Identity)
		send(w, state, err)
	})
	mux.HandleFunc("POST /api/environments", func(w http.ResponseWriter, r *http.Request) {
		var in Create
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		e, err := h.acquire(r.Context(), in, "Web")
		send(w, e, err)
	})
	mux.HandleFunc("POST /api/environments/{id}/{operation}", func(w http.ResponseWriter, r *http.Request) {
		op := r.PathValue("operation")
		var spec Spec
		if op == "add" {
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				send(w, nil, err)
				return
			}
		}
		e, err := h.modify(r.Context(), r.PathValue("id"), op, "Web", &spec)
		send(w, e, err)
	})
	mux.HandleFunc("POST /api/machines/{id}/{operation}", func(w http.ResponseWriter, r *http.Request) {
		err := h.Act(r.Context(), r.PathValue("id"), r.PathValue("operation"), "Web")
		send(w, map[string]bool{"accepted": err == nil}, err)
	})
	mux.HandleFunc("GET /api/machines/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		lines, _ := strconv.Atoi(r.URL.Query().Get("tail"))
		if lines <= 0 {
			lines = 200
		}
		logs, err := h.Logs(r.Context(), r.PathValue("id"), lines)
		send(w, map[string]string{"logs": logs}, err)
	})
	mux.HandleFunc("GET /api/machines/{id}/screenshot", func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		if err := h.Request(r.Context(), r.PathValue("id"), "screenshot", "", nil, &b); err != nil {
			send(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(b.Bytes())
	})
	mux.HandleFunc("PUT /api/machines/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		err := h.Request(r.Context(), r.PathValue("id"), "upload", path, r.Body, io.Discard)
		send(w, map[string]string{"path": path}, err)
	})
	mux.HandleFunc("GET /api/machines/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		out := &transferWriter{ResponseWriter: w}
		err := h.Request(r.Context(), r.PathValue("id"), "download", r.URL.Query().Get("path"), nil, out)
		if err != nil && !out.started {
			w.Header().Del("Content-Disposition")
			send(w, nil, err)
		}
		if err != nil && out.started {
			panic(http.ErrAbortHandler)
		}
	})
	return mux
}

type transferWriter struct {
	http.ResponseWriter
	started bool
}

func (w *transferWriter) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}
