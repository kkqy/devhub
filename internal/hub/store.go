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
	change  sync.Mutex
	metrics sync.RWMutex
	host    Host
	samples map[string]Sample
	history []Point
	last    time.Time
	issue   string
}

func Open(path string, engine Engine, templates []Template) (*Hub, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS environments(id TEXT PRIMARY KEY,body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS events(sequence INTEGER PRIMARY KEY,body TEXT NOT NULL);
 UPDATE environments SET body=json_set(body,'$.phase','failed','$.problem','运行服务重启，操作未完成，请重置或释放环境')
 WHERE json_extract(body,'$.phase') NOT IN ('active','failed');`)
	if err != nil {
		db.Close()
		return nil, err
	}
	h := &Hub{db: db, engine: engine, templates: templates}
	if d, ok := engine.(*Docker); ok {
		if err := h.openImages(d.images, cmp.Or(os.Getenv("DEVHUB_WINDOWS_WORKER"), d.worker+".exe"), d); err != nil {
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
		return e, errors.New("未找到环境，可能已释放")
	}
	if err != nil {
		return e, err
	}
	err = json.Unmarshal([]byte(data), &e)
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
	nodes, err := h.engine.List(ctx)
	var host Host
	if err == nil {
		host, err = h.engine.Metrics(ctx, nodes)
	}
	h.metrics.Lock()
	defer h.metrics.Unlock()
	if err != nil {
		h.issue = err.Error()
		return
	}
	h.issue = ""
	h.last = time.Now()
	h.host = host
	h.samples = map[string]Sample{}
	for _, m := range nodes {
		h.samples[m.ID] = m.Sample
	}
	if host.Total != 0 {
		point := Point{At: h.last, CPU: host.CPU, Memory: float64(host.Memory) / float64(host.Total) * 100}
		h.history = append(h.history, point)
		if len(h.history) > 721 {
			h.history = h.history[len(h.history)-721:]
		}
	}
}

func (h *Hub) Monitor(ctx context.Context) {
	h.Sample(ctx)
	tick := time.Tick(5 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			h.Sample(ctx)
		}
	}
}

// 同时匹配记录中的 ID 和 Docker 标签，避免按可复用的容器名操作其他项目。
func owner(m Instance, e Environment) (Allocation, bool) {
	if m.Environment != e.ID {
		return Allocation{}, false
	}
	for _, a := range e.Machines {
		if a.ID != "" && m.ID == a.ID && m.Role == a.Role && m.Kind == a.Kind {
			return a, true
		}
	}
	return Allocation{}, false
}

func (h *Hub) State(ctx context.Context) (State, error) {
	s := State{Templates: h.templates, Demo: h.demo}
	s.Images = h.imageList()
	var err error
	s.Environments, err = readRows[Environment](h.db, "SELECT body FROM environments ORDER BY rowid DESC")
	if err != nil {
		return s, err
	}
	s.Events, err = readRows[Event](h.db, "SELECT body FROM events ORDER BY sequence DESC LIMIT 200")
	if err != nil {
		return s, err
	}
	nodes, listErr := h.engine.List(ctx)
	h.metrics.RLock()
	defer h.metrics.RUnlock()
	s.Host, s.Updated, s.Error = h.host, h.last, h.issue
	s.History = slices.Clone(h.history)
	s.Machines = []Instance{}
	if listErr != nil {
		s.Error = listErr.Error()
		return s, nil
	}
	envs := map[string]Environment{}
	for _, e := range s.Environments {
		envs[e.ID] = e
	}
	for _, m := range nodes {
		if slices.ContainsFunc(s.Images.Jobs, func(j ImageJob) bool { return j.Container == m.ID }) {
			continue
		}
		if a, ok := owner(m, envs[m.Environment]); ok {
			m.Managed = true
			m.Image, m.OS, m.Cores = a.Image, a.OS, a.CPU
			m.Worker = !a.Native
			m.Limit = uint64(a.Memory) << 20
			for _, port := range a.Ports {
				m.Ports = append(m.Ports, fmt.Sprintf("%d/tcp → 来宾 %d", port, port))
			}
		} else {
			m.Managed, m.Worker = false, false
			m.Environment, m.Role, m.Kind = "", "", "container"
		}
		if stats, ok := h.samples[m.ID]; ok && m.State == "running" {
			if stats.Limit == 0 {
				stats.Limit = m.Limit
			}
			m.Sample = stats
		}
		s.Machines = append(s.Machines, m)
	}
	return s, nil
}
