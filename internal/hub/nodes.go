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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// 节点只负责操作本机 Docker。环境、权限、队列和快照索引统一由中心保存。
type remoteEngine struct {
	base, token string
	disks       []ImageFile
	accel       string
}

func (h *Hub) attach(raw string) error {
	if raw == "" {
		return nil
	}
	var cfg []struct {
		nodeOverrides
		Name  string `json:"name"`
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return errors.New("DEVHUB_NODES 需要 JSON 数组")
	}
	for _, c := range cfg {
		u, err := url.Parse(c.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || c.Token == "" || h.nodes[c.Name] != nil || !roleName.MatchString(c.Name) {
			return fmt.Errorf("节点 %q 的名称、地址或令牌无效", c.Name)
		}
		defaults := c.resolve(h.node(localNode).defaults)
		if err := defaults.validate(); err != nil {
			return fmt.Errorf("节点 %s，%w", c.Name, err)
		}
		h.nodes[c.Name] = &node{
			Engine:   &remoteEngine{base: strings.TrimRight(c.URL, "/"), token: c.Token},
			defaults: defaults,
			status:   NodeStatus{Name: c.Name, nodeLimits: defaults},
		}
		h.order = append(h.order, c.Name)
	}
	return nil
}

type nodeRequest struct {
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
	if err := r.call(ctx, "create", nodeRequest{Env: env, Spec: s}, &result); err != nil {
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
