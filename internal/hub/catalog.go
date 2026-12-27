package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// 项目自带的 YAML 保持只读。在控制台编辑时覆盖对应模板，撤销后恢复文件中的版本。
func (h *Hub) openCatalog() error {
	_, err := h.db.Exec(`CREATE TABLE IF NOT EXISTS template_edits(id TEXT PRIMARY KEY,body TEXT NOT NULL);
        CREATE TABLE IF NOT EXISTS snapshots(id TEXT PRIMARY KEY,body TEXT NOT NULL);
        UPDATE snapshots SET body=json_set(body,'$.stage','failed','$.problem','服务重启，快照未完成') WHERE json_extract(body,'$.stage')='saving';`)
	if err != nil {
		return err
	}
	return h.reloadTemplates()
}
func (h *Hub) reloadTemplates() error {
	overrides, err := readRows[Template](h.db, "SELECT body FROM template_edits ORDER BY id")
	if err != nil {
		return err
	}
	all := slices.Clone(h.baseTemplates)
	for _, t := range overrides {
		if i := slices.IndexFunc(all, func(v Template) bool { return v.ID == t.ID }); i < 0 {
			all = append(all, t)
		} else {
			all[i] = t
		}
	}
	h.templates = all
	return nil
}
func (h *Hub) listTemplates() []Template {
	h.templateMu.RLock()
	defer h.templateMu.RUnlock()
	return h.templates
}
func (h *Hub) catalogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/templates/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, t := range h.listTemplates() {
			if t.ID != r.PathValue("id") {
				continue
			}
			b, err := yaml.Marshal(t)
			if err != nil {
				send(w, nil, err)
				return
			}
			w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("PUT /api/templates/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var t Template
		dec := yaml.NewDecoder(r.Body)
		dec.KnownFields(true)
		if err := dec.Decode(&t); err != nil {
			send(w, nil, err)
			return
		}
		if !roleName.MatchString(id) || strings.TrimSpace(t.Name) == "" {
			send(w, nil, errors.New("请填写模板名和有效 ID，使用小写字母、数字和短横线"))
			return
		}
		t.ID = id
		if err := prepareSpecs(t.Machines); err != nil {
			send(w, nil, err)
			return
		}
		b, err := json.Marshal(t)
		if err != nil {
			send(w, nil, err)
			return
		}
		h.templateMu.Lock()
		defer h.templateMu.Unlock()
		if _, err = h.db.Exec("INSERT OR REPLACE INTO template_edits VALUES (?,?)", id, string(b)); err == nil {
			err = h.reloadTemplates()
		}
		send(w, t, err)
	})
	mux.HandleFunc("DELETE /api/templates/{id}", func(w http.ResponseWriter, r *http.Request) {
		h.templateMu.Lock()
		defer h.templateMu.Unlock()
		id := r.PathValue("id")
		result, err := h.db.Exec("DELETE FROM template_edits WHERE id=?", id)
		if err == nil {
			if count, _ := result.RowsAffected(); count == 0 {
				err = errors.New("内置模板由 YAML 管理，可以另存或编辑覆盖")
			} else {
				err = h.reloadTemplates()
			}
		}
		send(w, struct{}{}, err)
	})
}
