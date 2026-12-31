package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Hub struct {
	images    *imageLibrary
	db        *sql.DB
	engine    Engine
	templates []Template
	demo      bool
	jobs      sync.WaitGroup
	// 从空闲切换到操作中只需短暂占用，部署不同环境可以并行。
	change        sync.Mutex
	metrics       sync.RWMutex
	nodeMu        sync.RWMutex
	nodes         map[string]*node
	order         []string
	lease         int
	leaseDefault  int
	reschedule    chan struct{}
	creating      map[string]context.CancelFunc
	templateMu    sync.RWMutex
	baseTemplates []Template
	sessions      sync.Map
}

func Open(path string, engine Engine, templates []Template) (*Hub, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS environments(id TEXT PRIMARY KEY,body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS events(sequence INTEGER PRIMARY KEY,body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS scheduling(id INTEGER PRIMARY KEY,body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS preferences(kind TEXT NOT NULL,name TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(kind,name));
 INSERT OR IGNORE INTO scheduling(id,body) VALUES(1,'{}');
 UPDATE environments SET body=json_set(json_remove(body,'$.pending','$.upcoming','$.restoring'),'$.phase','failed','$.problem','运行服务重启，操作未完成，请重置或释放环境')
 WHERE json_extract(body,'$.phase') NOT IN ('active','failed','queued','expired','cancelled');`)
	if err != nil {
		db.Close()
		return nil, err
	}
	defaults, lease, err := limits()
	if err != nil {
		db.Close()
		return nil, err
	}
	accel := cmp.Or(os.Getenv("DEVHUB_VM_ACCEL"), "kvm")
	local := &node{Engine: engine, defaults: defaults, defaultAccel: accel, status: NodeStatus{Name: localNode, nodeLimits: defaults, Accel: accel}}
	h := &Hub{
		db: db, engine: engine, templates: templates, baseTemplates: templates,
		nodes: map[string]*node{localNode: local}, order: []string{localNode},
		lease: lease, leaseDefault: lease, reschedule: make(chan struct{}, 1),
		creating: map[string]context.CancelFunc{},
	}
	if err := h.openCatalog(); err != nil {
		db.Close()
		return nil, err
	}
	docker, ok := engine.(*Docker)
	if ok {
		if err := h.attach(os.Getenv("DEVHUB_NODES")); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := h.loadSettings(); err != nil {
		db.Close()
		return nil, err
	}
	if ok {
		if err := h.openImages(docker.images, cmp.Or(os.Getenv("DEVHUB_WINDOWS_WORKER"), docker.worker+".exe"), docker); err != nil {
			db.Close()
			return nil, err
		}
	}
	return h, nil
}

func (h *Hub) Close() error {
	if h.images != nil {
		h.images.cancel()
	}
	h.jobs.Wait()
	return h.db.Close()
}

func (h *Hub) save(e Environment) error {
	value, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = h.db.Exec("INSERT OR REPLACE INTO environments(id, body) VALUES(?,?)", e.ID, string(value))
	return err
}

func (h *Hub) get(id string) (Environment, error) {
	var data string
	var e Environment
	err := h.db.QueryRow("SELECT body FROM environments WHERE id = ?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return e, missingEnv
	}
	if err != nil {
		return e, err
	}
	err = json.Unmarshal([]byte(data), &e)
	e.Node = cmp.Or(e.Node, localNode)
	return e, err
}

func readRows[T any](db *sql.DB, query string) ([]T, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var item T
		if err := json.Unmarshal([]byte(data), &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (h *Hub) record(event Event) {
	b, _ := json.Marshal(event)
	if _, err := h.db.Exec("INSERT INTO events(body) VALUES (?)", string(b)); err != nil {
		fmt.Println("保存操作记录失败", err)
	}
}

func (h *Hub) Sample(ctx context.Context) {
	var group sync.WaitGroup
	for _, n := range h.nodeList() {
		group.Go(func() {
			n.sampling.Lock()
			defer n.sampling.Unlock()
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			ms, err := n.List(ctx)
			var host Host
			if err == nil {
				host, err = n.Metrics(ctx, ms)
			}
			h.metrics.Lock()
			defer h.metrics.Unlock()
			s := &n.status
			if err != nil {
				s.Issue = err.Error()
				return
			}
			s.Issue = ""
			s.Host = host
			s.Updated = time.Now()
			if r, ok := n.Engine.(*remoteEngine); ok {
				s.Disks = r.disks
				n.defaultAccel = r.accel
				if n.accelOverride == nil {
					s.Accel = r.accel
				}
			}
			if host.Total > 0 {
				s.History = append(s.History, Point{s.Updated, host.CPU, float64(host.Memory) * 100 / float64(host.Total)})
				if len(s.History) > 721 {
					s.History = s.History[len(s.History)-721:]
				}
			}
			n.samples = map[string]Sample{}
			trends := map[string][]Point{}
			for _, m := range ms {
				n.samples[m.ID] = m.Sample
				series := n.trends[m.ID]
				if m.State == "running" && m.Limit > 0 {
					series = append(series, Point{s.Updated, m.CPU, float64(m.Memory) * 100 / float64(m.Limit)})
					if len(series) > 720 {
						series = series[len(series)-720:]
					}
				}
				trends[m.ID] = series
			}
			n.trends = trends
		})
	}
	group.Wait()
}

func (h *Hub) Monitor(ctx context.Context) {
	h.Sample(ctx)
	h.maintain(ctx)
	tick := time.Tick(5 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.reschedule:
			h.maintain(ctx)
		case <-tick:
			h.Sample(ctx)
			h.maintain(ctx)
		}
	}
}

// 同时匹配记录中的 ID 和 Docker 标签，避免按可复用的容器名操作其他项目。
func owner(m Instance, e Environment) (Allocation, bool) {
	if m.Environment != e.ID || m.Node != "" && m.Node != cmp.Or(e.Node, localNode) {
		return Allocation{}, false
	}
	for _, a := range e.Machines {
		if a.ID != "" && m.ID == a.ID && m.Role == a.Role && m.Kind == a.Kind {
			return a, true
		}
	}
	return Allocation{}, false
}

func (m *Instance) describe(a Allocation) {
	m.Managed, m.Worker = true, !a.Native
	m.Image, m.OS, m.Cores = a.Image, a.OS, a.CPU
	if m.Limit == 0 {
		m.Limit = uint64(a.Memory) << 20
	}
	for _, port := range a.Ports {
		m.Ports = append(m.Ports, fmt.Sprintf("%d/tcp → 来宾 %d", port, port))
	}
}

func (h *Hub) State(ctx context.Context) (State, error) {
	u := actor(ctx)
	s := State{Templates: h.templateView(u), Demo: h.demo, User: u, Alerts: []string{}, Machines: []Instance{}, Environments: []Environment{}, Events: []Event{}}
	if u.admin() {
		edited, err := readRows[Template](h.db, "SELECT body FROM template_edits")
		if err != nil {
			return s, err
		}
		for _, v := range edited {
			s.Edited = append(s.Edited, v.ID)
		}
	}
	s.Images = h.imageList()
	var err error
	if s.Snapshots, err = h.snapshots(ctx); err != nil {
		return s, err
	}
	envs, err := readRows[Environment](h.db, "SELECT body FROM environments ORDER BY rowid DESC")
	if err != nil {
		return s, err
	}
	byID := map[string]Environment{}
	for _, e := range envs {
		e.Node = cmp.Or(e.Node, localNode)
		byID[e.ID] = e
		if u.sees(e) {
			s.Environments = append(s.Environments, u.environmentView(e))
		}
	}
	events, err := readRows[Event](h.db, "SELECT body FROM events ORDER BY sequence DESC LIMIT 200")
	if err != nil {
		return s, err
	}
	for _, ev := range events {
		if u.admin() || ev.Environment != "" && u.sees(byID[ev.Environment]) {
			if u.Role == "viewer" && ev.Error != "" {
				ev.Error = "操作失败，请联系项目操作员查看详情"
			}
			s.Events = append(s.Events, ev)
		}
	}
	rows := h.inspect(ctx, envs, s.Images.Jobs)
	h.metrics.RLock()
	defer h.metrics.RUnlock()
	s.DefaultLease = h.lease
	for _, row := range rows {
		n := row.source
		s.Nodes = append(s.Nodes, row.NodeStatus)
		if row.Name == localNode {
			s.Host, s.Updated, s.Error = row.Host, row.Updated, row.Issue
			s.History = row.History
		}
		if row.Issue != "" {
			s.Alerts = append(s.Alerts, row.Name+" · "+row.Issue)
		}
		if row.Host.Pressure >= row.PressurePercent {
			s.Alerts = append(s.Alerts, fmt.Sprintf("%s · 内存压力 %.2f%%，已达到 %g%% 阈值，暂停新分配", row.Name, row.Host.Pressure, row.PressurePercent))
		}
		if row.Available < 512 {
			s.Alerts = append(s.Alerts, row.Name+" · 可分配内存低于 512 MiB")
		}
		if row.Host.Capacity > 0 && row.Host.Disk > row.Host.Capacity/10*9 {
			s.Alerts = append(s.Alerts, row.Name+" · 磁盘已使用超过 90%")
		}
		for _, m := range row.machines {
			if slices.ContainsFunc(s.Images.Jobs, func(j ImageJob) bool { return j.Container == m.ID }) {
				continue
			}
			e := byID[m.Environment]
			if a, ok := owner(m, e); ok {
				if !u.sees(e) {
					continue
				}
				m.describe(a)
			} else {
				if !u.admin() {
					continue
				}
				if m.Environment != "" {
					s.Orphans = append(s.Orphans, row.Name+" · "+m.Name+" · "+m.Environment)
				}
				m.Managed, m.Worker = false, false
				m.Environment, m.Role, m.Kind = "", "", "container"
			}
			if trend := n.trends[m.ID]; len(trend) > 0 {
				m.History = trend[max(0, len(trend)-60):]
			}
			s.Machines = append(s.Machines, m)
		}
	}
	// 总览允许部分节点离线。各节点的连接错误仍保留在节点列表与告警中。
	if s.Error != "" && slices.ContainsFunc(s.Nodes, func(node NodeStatus) bool { return node.Issue == "" }) {
		s.Error = ""
	}
	s.Images = visibleImages(u, s.Images)
	return s, nil
}
