package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"devhub/internal/winimage"
)

func (h *Hub) imageList() ImageList {
	if h.demo {
		return ImageList{
			Accel:   h.acceleration(localNode),
			Sources: winimage.Sources,
			Disks: []ImageFile{
				{Name: "windows-11.qcow2", Size: 18 << 30, Modified: time.Now().Add(-96 * time.Hour), Refs: []string{"支付流程联调 · win11-desktop"}},
				{Name: "windows-10.qcow2", Size: 16 << 30, Modified: time.Now().Add(-190 * time.Hour), Refs: []string{"客户端兼容测试 · win10-client"}},
				{Name: "ubuntu-24.qcow2", Size: 6 << 30, Modified: time.Now().Add(-240 * time.Hour), Refs: []string{"搜索服务重构 · ubuntu-dev"}},
			},
			Media: []ImageFile{{Name: "win11-ltsc-zh-cn.iso", Size: 5274607616, Modified: time.Now().Add(-117 * time.Hour)}},
			Jobs:  []ImageJob{},
		}
	}
	if h.images == nil {
		return ImageList{}
	}
	v, err := h.images.list()
	if err != nil {
		v.Error = err.Error()
	}
	return v
}

func (h *Hub) imageRoutes(mux *http.ServeMux) {
	l := h.images
	mux.HandleFunc("GET /api/images", func(w http.ResponseWriter, r *http.Request) {
		send(w, visibleImages(actor(r.Context()), h.imageList()), nil)
	})
	if l == nil {
		mux.HandleFunc("/api/images/", func(w http.ResponseWriter, r *http.Request) {
			send(w, nil, errors.New("演示模式无法操作真实镜像"))
		})
		return
	}
	mux.HandleFunc("PUT /api/images/media/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		err := l.upload(name, r.Body)
		if err == nil {
			h.record(Event{At: time.Now(), Name: name, Action: "上传 ISO", Source: "Web"})
		}
		send(w, map[string]string{"name": name}, err)
	})
	mux.HandleFunc("DELETE /api/images/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		send(w, struct{}{}, l.removeFile(r.PathValue("name")))
	})
	mux.HandleFunc("POST /api/images/export", func(w http.ResponseWriter, r *http.Request) {
		var in exportRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		j, err := l.export(r.Context(), in)
		send(w, j, err)
	})
	for _, op := range []string{"download", "build"} {
		mux.HandleFunc("POST /api/images/"+op, func(w http.ResponseWriter, r *http.Request) {
			var in BuildRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				send(w, nil, err)
				return
			}
			j, err := l.create(in, op == "download")
			send(w, j, err)
		})
	}
	mux.HandleFunc("GET /api/images/jobs/{id}/credentials", func(w http.ResponseWriter, r *http.Request) {
		password, err := l.password(r.PathValue("id"))
		send(w, map[string]string{"username": "DevHub", "password": password}, err)
	})
	mux.HandleFunc("GET /api/images/jobs/{id}/frame", func(w http.ResponseWriter, r *http.Request) {
		img, err := l.console(r.Context(), r.PathValue("id"), nil)
		if err != nil {
			send(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(img)
	})
	mux.HandleFunc("POST /api/images/jobs/{id}/input", func(w http.ResponseWriter, r *http.Request) {
		var in winimage.Input
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		_, err := l.console(r.Context(), r.PathValue("id"), &in)
		send(w, struct{}{}, err)
	})
	mux.HandleFunc("POST /api/images/jobs/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		send(w, struct{}{}, l.action(r.Context(), r.PathValue("id"), r.PathValue("action")))
	})
}
