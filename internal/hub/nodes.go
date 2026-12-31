package hub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// 节点只负责操作本机 Docker。环境、权限、队列和快照索引统一由中心保存。
type remoteEngine struct {
	base, token string
	disks       []ImageFile
	accel       string
}

type nodeConfig struct {
	nodeOverrides
	Name    string `json:"name"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	fromEnv bool
}

func (h *Hub) remote(c nodeConfig) (*node, error) {
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || c.Token == "" || c.Name == localNode || !roleName.MatchString(c.Name) {
		return nil, fmt.Errorf("节点 %q 的名称、地址或令牌无效", c.Name)
	}
	defaults := c.resolve(h.node(localNode).defaults)
	if err := defaults.validate(); err != nil {
		return nil, fmt.Errorf("节点 %s，%w", c.Name, err)
	}
	c.URL = strings.TrimRight(c.URL, "/")
	n := &node{Engine: &remoteEngine{base: c.URL, token: c.Token}, config: c, defaults: defaults,
		status: NodeStatus{Name: c.Name, nodeLimits: defaults}}
	return n, nil
}

func (h *Hub) attach(raw string) error {
	var initial []nodeConfig
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &initial); err != nil {
			return errors.New("DEVHUB_NODES 需要 JSON 数组")
		}
	}
	entries := map[string]nodeConfig{}
	for _, c := range initial {
		if _, ok := entries[c.Name]; ok {
			return fmt.Errorf("节点 %q 重复", c.Name)
		}
		c.fromEnv = true
		entries[c.Name] = c
	}
	saved, err := overrides[nodeConfig](h.db, "node")
	if err != nil {
		return err
	}
	for name, c := range saved {
		if c == nil {
			delete(entries, name)
		} else {
			entries[name] = *c
		}
	}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		n, err := h.remote(entries[name])
		if err != nil {
			return err
		}
		h.nodes[name] = n
		h.order = append(h.order, name)
	}
	return nil
}

type nodeRequest struct {
	Accel                 string
	Checkpoint            Checkpoint
	ID, Env, Action, Path string
	Tail                  int
	Spec                  Spec
}
type nodeReport struct {
	Host    Host
	Samples map[string]Sample
	Disks   []ImageFile
	Accel   string
}

func (r *remoteEngine) call(ctx context.Context, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err = r.stream(ctx, path, bytes.NewReader(b), &buf); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(buf.Bytes(), out)
}
func (r *remoteEngine) stream(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, "POST", r.base+"/node/"+path, in)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连接节点失败，%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		message := strings.TrimSpace(string(b))
		if strings.HasPrefix(path, "worker?") && res.StatusCode == http.StatusBadRequest {
			// 保留 Worker 的原始错误，中心节点和本机复用同一套错误码。
			return errors.New(message)
		}
		return fmt.Errorf("节点返回 %s，%s", res.Status, message)
	}
	_, err = io.Copy(out, res.Body)
	return err
}
func (r *remoteEngine) List(ctx context.Context) ([]Instance, error) {
	var ms []Instance
	err := r.call(ctx, "list", nil, &ms)
	return ms, err
}
func (r *remoteEngine) Metrics(ctx context.Context, ms []Instance) (Host, error) {
	var report nodeReport
	if err := r.call(ctx, "metrics", nil, &report); err != nil {
		return Host{}, err
	}
	r.disks, r.accel = report.Disks, report.Accel
	for i := range ms {
		ms[i].Sample = report.Samples[ms[i].ID]
	}
	return report.Host, nil
}
func (r *remoteEngine) Network(ctx context.Context, env string) (string, error) {
	var id string
	err := r.call(ctx, "network", nodeRequest{Env: env}, &id)
	return id, err
}
func (r *remoteEngine) RemoveNetwork(ctx context.Context, id, env string) error {
	return r.call(ctx, "remove-network", nodeRequest{ID: id, Env: env}, nil)
}
func (r *remoteEngine) Create(ctx context.Context, env string, s Spec) (string, error) {
	var result struct{ ID, Problem string }
	if err := r.call(ctx, "create", nodeRequest{Env: env, Spec: s, Accel: s.accel}, &result); err != nil {
		return "", err
	}
	if result.Problem != "" {
		return result.ID, errors.New(result.Problem)
	}
	return result.ID, nil
}
func (r *remoteEngine) Action(ctx context.Context, id, op string) error {
	return r.call(ctx, "action", nodeRequest{ID: id, Action: op}, nil)
}
func (r *remoteEngine) writableSize(ctx context.Context, id string) (uint64, error) {
	var size uint64
	err := r.call(ctx, "size", nodeRequest{ID: id}, &size)
	return size, err
}
func (r *remoteEngine) Logs(ctx context.Context, id string, tail int) (string, error) {
	var logs string
	err := r.call(ctx, "logs", nodeRequest{ID: id, Tail: tail}, &logs)
	return logs, err
}
func (r *remoteEngine) Request(ctx context.Context, id, op, path string, in io.Reader, out io.Writer) error {
	q := url.Values{"id": {id}, "op": {op}, "path": {path}}
	return r.stream(ctx, "worker?"+q.Encode(), in, out)
}

func NodeHandler(d *Docker, token string) http.Handler {
	var sampling sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("POST /node/{op}", func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "节点令牌无效", 401)
			return
		}
		ctx := r.Context()
		op := r.PathValue("op")
		var in nodeRequest
		if op == "worker" {
			q := r.URL.Query()
			in.ID, in.Action, in.Path = q.Get("id"), q.Get("op"), q.Get("path")
		} else if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		switch op {
		case "checkpoint":
			saved, err := d.checkpoint(ctx, in.Action, in)
			send(w, saved, err)
			return
		case "network", "remove-network", "create":
			if !roleName.MatchString(in.Env) || !strings.HasPrefix(in.Env, "env-") {
				send(w, nil, errors.New("环境标识无效"))
				return
			}
			switch op {
			case "network":
				id, err := d.Network(ctx, in.Env)
				send(w, id, err)
			case "remove-network":
				send(w, nil, d.RemoveNetwork(ctx, in.ID, in.Env))
			case "create":
				if err := in.Spec.prepare(); err != nil {
					send(w, nil, err)
					return
				}
				in.Spec.accel = in.Accel
				id, err := d.Create(ctx, in.Env, in.Spec)
				result := map[string]string{"id": id}
				if err != nil {
					result["problem"] = err.Error()
				}
				write(w, 200, result)
			}
			return
		}
		ms, err := d.List(ctx)
		if err != nil {
			send(w, nil, err)
			return
		}
		switch op {
		case "list":
			write(w, 200, ms)
			return
		case "metrics":
			sampling.Lock()
			host, err := d.Metrics(ctx, ms)
			sampling.Unlock()
			if err != nil {
				send(w, nil, err)
				return
			}
			report := nodeReport{Host: host, Samples: map[string]Sample{}, Accel: cmp.Or(os.Getenv("DEVHUB_VM_ACCEL"), "kvm")}
			for _, m := range ms {
				report.Samples[m.ID] = m.Sample
			}
			entries, _ := os.ReadDir(d.images)
			for _, f := range entries {
				if !f.Type().IsRegular() || !diskName.MatchString(f.Name()) {
					continue
				}
				info, err := f.Info()
				if err != nil {
					continue
				}
				file := ImageFile{Name: f.Name(), Size: info.Size(), Modified: info.ModTime()}
				if s, err := os.Stat(filepath.Join(d.images, file.Name+".state")); err == nil && s.IsDir() {
					file.Firmware, file.OS = "uefi", "windows"
				}
				report.Disks = append(report.Disks, file)
			}
			write(w, 200, report)
			return
		}
		if !slices.ContainsFunc(ms, func(m Instance) bool {
			return m.ID == in.ID && m.Role != "" && strings.HasPrefix(m.Environment, "env-")
		}) {
			send(w, nil, denied)
			return
		}
		switch op {
		case "size":
			size, err := d.writableSize(ctx, in.ID)
			send(w, size, err)
		case "logs":
			logs, err := d.Logs(ctx, in.ID, in.Tail)
			send(w, logs, err)
		case "action":
			if !slices.Contains([]string{"start", "unpause", "pause", "restart", "delete", "stop"}, in.Action) {
				send(w, nil, denied)
				return
			}
			send(w, nil, d.Action(ctx, in.ID, in.Action))
		case "worker":
			out := &transferWriter{ResponseWriter: w}
			if err := d.Request(ctx, in.ID, in.Action, in.Path, r.Body, out); err != nil {
				if out.started {
					panic(http.ErrAbortHandler)
				}
				http.Error(w, err.Error(), 400)
			}
		default:
			http.NotFound(w, r)
		}
	})
	return mux
}

func (h *Hub) nodeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/settings/nodes", func(w http.ResponseWriter, r *http.Request) {
		type view struct {
			Name    string `json:"name"`
			URL     string `json:"url"`
			FromEnv bool   `json:"from_env"`
		}
		list := []view{}
		for _, n := range h.nodeList() {
			if n.status.Name != localNode {
				list = append(list, view{n.status.Name, n.config.URL, n.config.fromEnv})
			}
		}
		send(w, list, nil)
	})
	for _, route := range []string{"POST /api/settings/nodes", "PATCH /api/settings/nodes/{name}", "DELETE /api/settings/nodes/{name}"} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			err := h.changeNode(r)
			send(w, true, err)
		})
	}
}

func (h *Hub) changeNode(r *http.Request) error {
	var in struct{ Name, URL, Token string }
	if r.Method != http.MethodDelete && json.NewDecoder(r.Body).Decode(&in) != nil {
		return errors.New("请填写节点连接信息")
	}
	h.change.Lock()
	defer h.change.Unlock()
	name := r.PathValue("name")
	create := r.Method == http.MethodPost
	if create {
		name = strings.TrimSpace(in.Name)
	}
	if name == "" || name == localNode {
		return errors.New("请为附加节点指定名称，local 是本机保留名")
	}
	current := h.node(name)
	if create && current != nil {
		return errors.New("该节点名称已存在")
	}
	if !create && current == nil {
		return errors.New("找不到指定节点")
	}
	var next *node
	var saved *nodeConfig
	action := "修改节点连接"
	ctx := r.Context()
	if r.Method == http.MethodDelete {
		var busy bool
		err := h.db.QueryRowContext(ctx, `SELECT EXISTS(
            SELECT 1 FROM environments WHERE json_extract(body,'$.phase')!='cancelled'
              AND (json_extract(body,'$.node')=? OR json_extract(body,'$.requested_node')=?)
            UNION ALL SELECT 1 FROM snapshots WHERE json_extract(body,'$.node')=?)`, name, name, name).Scan(&busy)
		if err != nil {
			return err
		}
		if busy {
			return errors.New("该节点仍有环境、排队任务或快照，处理完后才能移除")
		}
		action = "移除节点"
	} else {
		c := nodeConfig{Name: name, URL: strings.TrimSpace(in.URL), Token: strings.TrimSpace(in.Token)}
		if current != nil {
			c.nodeOverrides = current.config.nodeOverrides
			c.Token = cmp.Or(c.Token, current.config.Token)
		} else {
			action = "添加节点"
		}
		var err error
		next, err = h.remote(c)
		if err != nil {
			return err
		}
		if h.demo {
			next.defaultAccel = "kvm"
			if current == nil {
				next.Engine = &demoEngine{start: time.Now(), samples: map[string]Sample{}}
			} else {
				next.Engine = current.Engine
			}
		}
		cfg, err := h.readSettings()
		if err != nil {
			return err
		}
		next.apply(cfg.Nodes[name])
		saved = &next.config
	}
	if err := h.savePreference(ctx, "node", name, saved); err != nil {
		return err
	}
	h.nodeMu.Lock()
	if next == nil {
		delete(h.nodes, name)
		h.order = slices.DeleteFunc(h.order, func(v string) bool { return v == name })
	} else {
		h.nodes[name] = next
		if create {
			h.order = append(h.order, name)
		}
	}
	h.nodeMu.Unlock()
	h.record(Event{At: time.Now(), Name: name, Node: name, Source: actor(ctx).Name, Action: action})
	return nil
}
