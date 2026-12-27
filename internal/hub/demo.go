package hub

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// 演示模式使用独立的内存数据库，不接触宿主机及真实容器。
type demoEngine struct {
	mu      sync.Mutex
	nodes   []Instance
	samples map[string]Sample
	start   time.Time
}

func Demo(templates []Template) (*Hub, error) {
	now := time.Now().Truncate(time.Second)
	d := &demoEngine{start: now, samples: map[string]Sample{}}
	h, err := Open(":memory:", d, templates)
	if err != nil {
		return nil, err
	}
	h.demo = true
	if os.Getenv("DEVHUB_MAX_VMS") == "" {
		h.node(localNode).defaults.MaxVMs = 4
		h.node(localNode).status.MaxVMs = 4
	}
	envs := []Environment{
		{ID: "env-d827cd2e", Name: "支付流程联调", Template: "desktop"},
		{ID: "env-43d1ac8b", Name: "订单接口回归", Template: "backend"},
		{ID: "env-17be568c", Name: "客户端兼容测试", Template: "desktop"},
		{ID: "env-234fa98c", Name: "搜索服务重构", Template: "linux"},
	}
	for i := range envs {
		envs[i].Created = now.Add(-time.Hour * time.Duration(3+i*4))
		envs[i].Network = envs[i].ID
		envs[i].Node = localNode
		envs[i].Project = "demo"
		envs[i].Owner = "admin"
		envs[i].Pinned = true
		envs[i].Phase = "active"
	}
	for i, row := range []struct {
		env                int
		name, image, state string
		cpu                float64
		mem                int
	}{
		{0, "payment-api", "ubuntu:24.04", "running", 18.4, 540},
		{0, "win11-desktop", "windows-11.qcow2", "running", 37.2, 3840},
		{1, "order-service", "golang:1.25", "running", 9.6, 326},
		{1, "redis-cache", "redis:7-alpine", "running", 2.1, 96},
		{2, "win10-client", "windows-10.qcow2", "stopped", 0, 0},
		{2, "gateway", "nginx:alpine", "running", 4.8, 82},
		{3, "search-index", "debian:12", "paused", 0, 0},
		{3, "ubuntu-dev", "ubuntu-24.qcow2", "running", 17.3, 1940},
		{1, "order-db", "postgres:17", "running", 14.1, 826},
		{-1, "registry", "registry:2", "running", 1.6, 108},
		{-1, "legacy-proxy", "nginx:1.26", "stopped", 0, 0},
	} {
		s := Spec{Role: row.name, Image: row.image, OS: "linux", Kind: "container", CPU: 2, Memory: 2048}
		if strings.HasSuffix(s.Image, ".qcow2") {
			s.Kind = "vm"
			s.Memory = 8192
			s.CPU = 4
			if strings.HasPrefix(s.Image, "windows") {
				s.OS = "windows"
			}
		}
		env := ""
		if row.env >= 0 {
			env = envs[row.env].ID
		}
		id, _ := d.Create(context.Background(), env, s)
		m := &d.nodes[len(d.nodes)-1]
		m.State, m.Status = row.state, row.state
		m.Created = now.Add(-time.Duration(i*79+22) * time.Minute)
		m.IP = fmt.Sprintf("172.%d.0.%d", 21+row.env, 2+i)
		if m.State == "running" {
			m.Health = "healthy"
		}
		if m.State == "stopped" {
			m.IP = ""
			m.State = "exited"
		}
		if env != "" {
			envs[row.env].Machines = append(envs[row.env].Machines, Allocation{Spec: s, ID: id})
		} else {
			m.Network = "bridge"
		}
		d.samples[id] = Sample{CPU: &row.cpu, Memory: uint64(row.mem) << 20, Limit: uint64(s.Memory) << 20, RX: uint64(i+53) << 20, TX: uint64(i+24) << 20}
	}
	for i := len(envs) - 1; i >= 0; i-- {
		if err := h.save(envs[i]); err != nil {
			return nil, err
		}
	}
	for i, event := range []Event{
		{Name: "客户端兼容测试", Action: "创建环境", Source: "MCP"},
		{Name: "订单接口回归", Action: "添加机器", Source: "Web"},
		{Name: "搜索服务重构", Action: "暂停机器 · search-index", Source: "Web"},
		{Name: "支付流程联调", Action: "启动机器 · payment-api", Source: "MCP"},
		{Name: "支付流程联调", Action: "启动机器 · win11-desktop", Source: "Web"},
	} {
		event.At = now.Add(-time.Duration([]int{73, 52, 38, 19, 4}[i]) * time.Minute)
		h.record(event)
	}
	for i := 720; i > 0; i-- {
		at := now.Add(-time.Duration(i) * 5 * time.Second)
		c, m := d.load(at)
		h.node(localNode).status.History = append(h.node(localNode).status.History, Point{at, &c, m})
	}
	return h, nil
}

func (d *demoEngine) load(now time.Time) (float64, float64) {
	x := now.Sub(d.start).Seconds() / 20
	return 32 + 8*math.Sin(.41*x) + 7*math.Sin(.96*x) + 3*math.Sin(2.18*x) + 2.5*math.Cos(3*x), 56 + 5*math.Sin(.26*x) + 2*math.Cos(1.2*x) + 3*math.Sin(.86*x)
}
func (d *demoEngine) Metrics(_ context.Context, nodes []Instance) (Host, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, m := d.load(time.Now())
	for i, n := range nodes {
		nodes[i].Sample = d.samples[n.ID]
	}
	return Host{Name: "dev-node-01", Version: "28.3.2", Platform: "Ubuntu 24.04 LTS", Cores: 16, KVM: true, CPU: &c, Memory: uint64(m / 100 * (96 << 30)), Total: 96 << 30, Disk: 186 << 30, Capacity: 512 << 30}, nil
}
func (d *demoEngine) List(context.Context) ([]Instance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.nodes), nil
}
func (d *demoEngine) Network(_ context.Context, id string) (string, error) { return id, nil }
func (d *demoEngine) RemoveNetwork(context.Context, string, string) error  { return nil }
func (d *demoEngine) Create(_ context.Context, env string, s Spec) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := strings.ToLower(rand.Text())
	d.nodes = append(d.nodes, Instance{ID: id, Name: s.Role, Role: s.Role, Environment: env, Kind: s.Kind, Image: s.Image, Network: "devhub-" + env, IP: fmt.Sprintf("172.25.0.%d", len(d.nodes)+2), Created: time.Now(), State: "created", OS: s.OS})
	cpu := 1.4
	d.samples[id] = Sample{CPU: &cpu, Memory: 22 << 20, Limit: uint64(s.Memory) << 20}
	return id, nil
}
func (d *demoEngine) Action(_ context.Context, id, op string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, n := range d.nodes {
		if n.ID != id {
			continue
		}
		if op == "delete" {
			d.nodes = slices.Delete(d.nodes, i, i+1)
			delete(d.samples, id)
			return nil
		}
		state := map[string]string{"stop": "exited", "pause": "paused", "start": "running", "restart": "running", "unpause": "running"}[op]
		if state == "" {
			return errors.New("不支持该操作")
		}
		d.nodes[i].State, d.nodes[i].Status = state, state
		d.nodes[i].Health = ""
		if state == "running" {
			d.nodes[i].Health = "healthy"
			if n.IP == "" {
				d.nodes[i].IP = "172.23.0.12"
			}
		}
		return nil
	}
	return errors.New("机器不存在")
}
func (d *demoEngine) Logs(_ context.Context, id string, tail int) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, n := range d.nodes {
		if n.ID != id {
			continue
		}
		return fmt.Sprintf("%s   启动 %s\n%s   连接到网络 %s\n%s   实例状态 %s\n", n.Created.Format(time.TimeOnly), n.Name, n.Created.Add(time.Second).Format(time.TimeOnly), n.Network, time.Now().Format(time.TimeOnly), n.State), nil
	}
	return "", errors.New("机器不存在")
}
func (d *demoEngine) Request(context.Context, string, string, string, io.Reader, io.Writer) error {
	return errors.New("演示模式没有连接实际机器，无法执行此操作")
}
