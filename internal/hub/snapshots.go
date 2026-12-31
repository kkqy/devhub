package hub

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Snapshot struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Environment string                `json:"environment"`
	Project     string                `json:"project,omitempty"`
	Owner       string                `json:"owner"`
	Node        string                `json:"node"`
	Created     time.Time             `json:"created"`
	Stage       string                `json:"stage"`
	Problem     string                `json:"problem,omitempty"`
	Machines    []Spec                `json:"machines"`
	Saved       map[string]Checkpoint `json:"saved,omitempty"`
}
type snapshotInput struct {
	Environment string `json:"environment"`
	Name        string `json:"name"`
}
type snapshotRef struct {
	Snapshot string `json:"snapshot"`
}

func (s Snapshot) accessible(u Identity) bool {
	return u.sees(Environment{Owner: s.Owner, Project: s.Project})
}
func (h *Hub) snapshots(ctx context.Context) ([]Snapshot, error) {
	list, err := readRows[Snapshot](h.db, "SELECT body FROM snapshots ORDER BY rowid DESC")
	u := actor(ctx)
	list = slices.DeleteFunc(list, func(s Snapshot) bool { return !s.accessible(u) })
	for i := range list {
		list[i].Saved = nil
		if u.Role == "viewer" {
			for j := range list[i].Machines {
				list[i].Machines[j].hideCommands()
			}
		}
	}
	return list, err
}
func (h *Hub) saveSnapshot(s Snapshot) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = h.db.Exec("INSERT OR REPLACE INTO snapshots VALUES(?,?)", s.ID, string(b))
	return err
}
func (h *Hub) snapshot(ctx context.Context, id string) (Snapshot, error) {
	var s Snapshot
	var body string
	if err := h.db.QueryRow("SELECT body FROM snapshots WHERE id=?", id).Scan(&body); err != nil {
		return s, errors.New("找不到快照")
	}
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		return s, err
	}
	if !s.accessible(actor(ctx)) || actor(ctx).Role == "viewer" {
		return Snapshot{}, denied
	}
	return s, nil
}
func (h *Hub) checkpointNode(name string) (checkpointEngine, error) {
	if n := h.node(name); n != nil {
		if driver, ok := n.Engine.(checkpointEngine); ok {
			return driver, nil
		}
	}
	return nil, errors.New("快照所在节点不可用")
}

func (h *Hub) stopped(ctx context.Context, e Environment) error {
	if e.Phase != "active" && e.Phase != "expired" && e.Phase != "failed" {
		return errors.New("请等待当前操作完成")
	}
	n := h.node(e.Node)
	if n == nil {
		return errors.New("原宿主机未配置")
	}
	nodes, err := n.List(ctx)
	if err != nil {
		return err
	}
	for _, m := range nodes {
		if _, ok := owner(m, e); ok && m.State != "exited" && m.State != "created" {
			return errors.New("请先停止整套环境并等待关机完成")
		}
	}
	return nil
}
func (h *Hub) takeSnapshot(ctx context.Context, in snapshotInput) (Snapshot, error) {
	h.change.Lock()
	defer h.change.Unlock()
	var s Snapshot
	e, err := h.permitted(ctx, in.Environment, true)
	if err != nil {
		return s, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return s, errors.New("请填写快照名称")
	}
	driver, err := h.checkpointNode(e.Node)
	if err != nil {
		return s, err
	}
	if err = h.stopped(ctx, e); err != nil {
		return s, err
	}
	s = Snapshot{ID: "snap-" + strings.ToLower(rand.Text()[:12]), Name: in.Name, Environment: e.ID, Owner: e.Owner, Project: e.Project, Node: e.Node, Created: time.Now(), Stage: "saving", Saved: map[string]Checkpoint{}}
	for _, a := range e.Machines {
		if a.ID == "" {
			return s, errors.New("机器缺失，无法保存快照")
		}
		s.Machines = append(s.Machines, a.Spec)
		s.Saved[a.Role] = Checkpoint{Key: s.ID + "-" + a.Role}
	}
	if err = h.saveSnapshot(s); err != nil {
		return s, err
	}
	e.Phase = "snapshotting"
	if err = h.save(e); err != nil {
		_, _ = h.db.Exec("DELETE FROM snapshots WHERE id=?", s.ID)
		return s, err
	}
	work := s
	work.Saved = maps.Clone(s.Saved)
	h.run(e, actor(ctx).Name, "保存快照", func(ctx context.Context, e *Environment) error {
		for _, a := range e.Machines {
			item, err := driver.checkpoint(ctx, "capture", nodeRequest{ID: a.ID, Spec: a.Spec, Env: e.ID, Checkpoint: work.Saved[a.Role]})
			if err != nil {
				work.Stage, work.Problem = "failed", err.Error()
				return errors.Join(err, h.saveSnapshot(work))
			}
			work.Saved[a.Role] = item
		}
		work.Stage = "ready"
		return h.saveSnapshot(work)
	})
	return s, nil
}
func (h *Hub) spawnSnapshot(ctx context.Context, e Environment, a Allocation) (string, error) {
	s, err := h.snapshot(ctx, e.Snapshot)
	if err != nil {
		return "", err
	}
	driver, err := h.checkpointNode(e.Node)
	if err != nil {
		return "", err
	}
	if s.Node != e.Node || s.Stage != "ready" {
		return "", errors.New("快照节点或状态不匹配")
	}
	result, err := driver.checkpoint(ctx, "restore", nodeRequest{Accel: h.acceleration(e.Node), Spec: a.Spec, Env: e.ID, Checkpoint: s.Saved[a.Role]})
	if err != nil {
		return "", err
	}
	return result.Image, nil
}
func (h *Hub) restore(ctx context.Context, id string) (Environment, error) {
	h.change.Lock()
	defer h.change.Unlock()
	s, err := h.snapshot(ctx, id)
	if err != nil {
		return Environment{}, err
	}
	e, err := h.permitted(ctx, s.Environment, true)
	if err != nil {
		return e, errors.New("原环境不可用，请从快照创建副本")
	}
	if e.Node != s.Node || s.Stage != "ready" {
		return e, errors.New("快照节点或状态不匹配")
	}
	if err = h.stopped(ctx, e); err != nil {
		return e, err
	}
	driver, err := h.checkpointNode(s.Node)
	if err != nil {
		return e, err
	}
	target := e
	target.Snapshot, target.Template, target.Machines = s.ID, "", nil
	for _, spec := range s.Machines {
		if err = h.checkDisk(s.Node, &spec); err != nil {
			return e, err
		}
		if _, err = driver.checkpoint(ctx, "verify", nodeRequest{Checkpoint: s.Saved[spec.Role]}); err != nil {
			return e, fmt.Errorf("快照检查失败，%w", err)
		}
		target.Machines = append(target.Machines, Allocation{Spec: spec, Restored: true})
	}
	if err = h.checkStart(ctx, target, "*"); err != nil {
		return e, err
	}
	e.Phase = "restoring"
	// 重建期间同时引用旧配置和新快照，直到原有机器清理完成。
	e.Restoring = s.ID
	e.Upcoming = slices.Clone(target.Machines)
	if err = h.save(e); err != nil {
		return e, err
	}
	h.run(e, actor(ctx).Name, "恢复快照", func(ctx context.Context, current *Environment) error {
		if err := h.remove(ctx, current); err != nil {
			current.Restoring = ""
			current.Upcoming = nil
			return err
		}
		*current = target
		current.Phase = "restoring"
		current.setExpiry(time.Now())
		if err := h.save(*current); err != nil {
			return err
		}
		return h.provision(ctx, current)
	})
	return e, nil
}

func (h *Hub) dropSnapshot(ctx context.Context, id string) error {
	h.change.Lock()
	defer h.change.Unlock()
	s, err := h.snapshot(ctx, id)
	if err != nil {
		return err
	}
	if s.Stage == "saving" {
		return errors.New("快照正在保存")
	}
	var count int
	if err = h.db.QueryRow(`SELECT count(*) FROM environments WHERE json_extract(body,'$.snapshot')=? OR json_extract(body,'$.restoring')=?`, s.ID, s.ID).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errors.New("仍有环境使用此快照，请先释放关联环境")
	}
	driver, err := h.checkpointNode(s.Node)
	if err != nil {
		return err
	}
	for _, item := range s.Saved {
		if _, err = driver.checkpoint(ctx, "remove", nodeRequest{Checkpoint: item}); err != nil {
			return err
		}
	}
	_, err = h.db.Exec("DELETE FROM snapshots WHERE id=?", id)
	return err
}

func (h *Hub) snapshotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/snapshots", func(w http.ResponseWriter, r *http.Request) {
		list, err := h.snapshots(r.Context())
		send(w, list, err)
	})
	mux.HandleFunc("POST /api/snapshots", func(w http.ResponseWriter, r *http.Request) {
		var in snapshotInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			send(w, nil, err)
			return
		}
		s, err := h.takeSnapshot(r.Context(), in)
		send(w, s, err)
	})
	mux.HandleFunc("DELETE /api/snapshots/{id}", func(w http.ResponseWriter, r *http.Request) {
		send(w, struct{}{}, h.dropSnapshot(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/snapshots/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		e, err := h.restore(r.Context(), r.PathValue("id"))
		send(w, e, err)
	})
}
func (h *Hub) snapshotTools(server *mcp.Server) {
	tool(server, "snapshot_list", "查看当前账号可见的快照和保存结果。", func(ctx context.Context, _ struct{}) (any, error) {
		list, err := h.snapshots(ctx)
		return map[string]any{"snapshots": list}, err
	})
	tool(server, "snapshot_create", "为已停止的环境保存磁盘和容器数据，不保存运行中的进程。", func(ctx context.Context, in snapshotInput) (any, error) { return h.takeSnapshot(ctx, in) })
	tool(server, "snapshot_restore", "覆盖已停止的原环境并启动。要保留原环境请改用 env_acquire 的 snapshot 参数。", func(ctx context.Context, in snapshotRef) (any, error) { return h.restore(ctx, in.Snapshot) })
	tool(server, "snapshot_delete", "永久删除未被环境引用的快照。", func(ctx context.Context, in snapshotRef) (any, error) {
		err := h.dropSnapshot(ctx, in.Snapshot)
		return map[string]bool{"deleted": err == nil}, err
	})
}
