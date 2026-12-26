package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func send(w http.ResponseWriter, data any, err error) {
	if err != nil {
		write(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	write(w, http.StatusOK, data)
}

func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	h.imageRoutes(mux)
	mux.Handle("/mcp", h.mcpHandler())
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		state, err := h.State(r.Context())
		state.Auth = r.Header.Get("X-DevHub-Auth") == "enabled"
		send(w, state, err)
	})
	mux.HandleFunc("POST /api/environments", func(w http.ResponseWriter, r *http.Request) {
		var in Create
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		e, err := h.Acquire(in, "Web")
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
		e, err := h.Modify(r.PathValue("id"), op, "Web", &spec)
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
