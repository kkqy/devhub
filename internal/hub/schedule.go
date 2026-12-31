package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const localNode = "local"

type NodeStatus struct {
	nodeLimits
	Name      string      `json:"name"`
	Host      Host        `json:"host"`
	Updated   time.Time   `json:"updated,omitzero"`
	Issue     string      `json:"error,omitempty"`
	Available int         `json:"available_mib"`
	Allocated int         `json:"allocated_mib"`
	VMs       int         `json:"vms"`
	Queued    int         `json:"queued"`
	Accel     string      `json:"accel"`
	Disks     []ImageFile `json:"disks,omitempty"`
	History   []Point     `json:"history,omitempty"`
}
type node struct {
	Engine
	config        nodeConfig
	defaultAccel  string
	accelOverride *string
	defaults      nodeLimits
	status        NodeStatus
	samples       map[string]Sample
	trends        map[string][]Point
	sampling      sync.Mutex
}

type inventory struct {
	NodeStatus
	source   *node
	machines []Instance
	vmIssue  string
	// 已分配给每个环境的预算。重置、恢复和启动只检查增量。
	reserved map[string]demand
}
type demand struct{ memory, vms int }

func (d *demand) add(s Spec) {
	d.memory += s.Memory
	if s.Kind == "vm" {
		d.vms++
		d.memory += 512
	}
}
func need(ms []Allocation) demand {
	var d demand
	for _, m := range ms {
		d.add(m.Spec)
	}
	return d
}

func (h *Hub) node(name string) *node {
	h.nodeMu.RLock()
	defer h.nodeMu.RUnlock()
	return h.nodes[cmp.Or(name, localNode)]
}

// 一次采样或查询使用同一批节点，等待远端响应时不占用节点列表锁。
func (h *Hub) nodeList(names ...string) []*node {
	h.nodeMu.RLock()
	defer h.nodeMu.RUnlock()
	if len(names) == 0 {
		names = h.order
	}
	nodes := make([]*node, 0, len(names))
	for _, name := range names {
		if n := h.nodes[name]; n != nil {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func (h *Hub) inspect(ctx context.Context, envs []Environment, jobs []ImageJob, names ...string) []inventory {
	nodes := h.nodeList(names...)
	results := make([]inventory, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		name := n.status.Name
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			h.metrics.RLock()
			status := n.status
			h.metrics.RUnlock()
			_, remote := n.Engine.(*remoteEngine)
			_, local := n.Engine.(*Docker)
			var machines []Instance
			var err error
			// 故障节点由周期采样负责重连，避免每次查看状态和调度都等待网络超时。
			if !remote || status.Issue == "" {
				machines, err = n.List(ctx)
			}
			h.metrics.RLock()
			for i := range machines {
				m := &machines[i]
				m.Node = name
				m.Sample = n.samples[m.ID]
			}
			h.metrics.RUnlock()
			row := inventory{NodeStatus: status, source: n, machines: machines, reserved: map[string]demand{}}
			if err != nil {
				row.Issue = err.Error()
			}
			if local {
				// 刚刚有其他进程申请了内存时，不能只使用上一次的定时采样。
				readHost(&row.Host)
			}
			if remote && row.Updated.IsZero() && row.Issue == "" {
				row.Issue = "等待节点首次上报"
			}
			if row.Issue == "" && !row.Updated.IsZero() && time.Since(row.Updated) > 40*time.Second && !h.demo {
				row.Issue = "节点指标已过期"
			}
			if (local || remote) && row.Issue == "" && row.Accel != "tcg" && !row.Host.KVM {
				row.vmIssue = fmt.Sprintf("节点 %s 未检测到 KVM，请启用 KVM 或在调度设置中选择软件模拟", row.Name)
			}
			running := map[string]Instance{}
			for _, m := range machines {
				if m.State == "running" || m.State == "paused" || m.State == "restarting" {
					running[m.ID] = m
				}
			}
			available := int((row.Host.Total - min(row.Host.Total, row.Host.Memory)) >> 20)
			measured := 0
			for _, e := range envs {
				if cmp.Or(e.Node, localNode) != name {
					continue
				}
				if e.Phase == "queued" {
					row.Queued++
					continue
				}
				var d demand
				for _, a := range e.Machines {
					m, live := running[a.ID]
					if live {
						_, live = owner(m, e)
					}
					if live || e.Phase == "creating" || e.Phase == "resetting" || e.Phase == "restoring" || e.Pending == "*" || (e.Pending != "" && e.Pending == a.Role) {
						d.add(a.Spec)
						if live {
							limit := a.Memory
							if a.Kind == "vm" {
								limit += 512
							}
							measured += min(int(m.Memory>>20), limit)
						}
					}
				}
				if len(e.Upcoming) > 0 {
					d = need(e.Upcoming)
				}
				row.reserved[e.ID] = d
				row.Allocated += d.memory
				row.VMs += d.vms
			}
			if name == localNode {
				for _, j := range jobs {
					m, live := running[j.Container]
					if j.Stage == "waiting" {
						row.Queued++
					}
					if live || slices.Contains([]string{"preparing", "installing", "stopping", "booting", "verifying", "review", "saving"}, j.Stage) {
						row.Allocated += j.Memory + 512
						row.VMs++
						measured += min(int(m.Memory>>20), j.Memory+512)
					}
				}
			}
			if row.Host.Total == 0 {
				if local || remote {
					row.Issue = cmp.Or(row.Issue, "暂时无法读取可用内存")
				} else if row.Issue == "" {
					available = 32768
				}
			}
			// 已计入物理用量的部分不再重复扣除。尚未驻留的额度须为后续启动保留。
			if row.Issue == "" {
				row.Available = max(0, available-row.Reserve-max(0, row.Allocated-measured))
			}
			results[i] = row
		})
	}
	wg.Wait()
	return results
}

func (h *Hub) inventory(ctx context.Context, selected ...string) ([]inventory, error) {
	for _, name := range selected {
		if h.node(name) == nil {
			return nil, errors.New("未配置指定的宿主机")
		}
	}
	envs, err := readRows[Environment](h.db, "SELECT body FROM environments")
	if err != nil {
		return nil, err
	}
	var jobs []ImageJob
	if h.images != nil {
		jobs, err = readRows[ImageJob](h.db, "SELECT body FROM image_jobs WHERE json_extract(body,'$.stage')!='ready'")
		if err != nil {
			return nil, err
		}
	}
	return h.inspect(ctx, envs, jobs, selected...), nil
}

func (i inventory) shortage(d demand) string {
	if i.Issue != "" {
		return i.Issue
	}
	if d.vms > 0 && i.vmIssue != "" {
		return i.vmIssue
	}
	if i.Host.Pressure >= i.PressurePercent && (d.vms > 0 || d.memory > 0) {
		return fmt.Sprintf("内存压力 %.2f%%，已达到 %g%% 阈值，等待系统恢复", i.Host.Pressure, i.PressurePercent)
	}
	if d.vms > 0 && i.VMs+d.vms > i.MaxVMs {
		return fmt.Sprintf("虚拟机已用 %d/%d 台，还需要 %d 台", i.VMs, i.MaxVMs, d.vms)
	}
	if d.memory > i.Available {
		return fmt.Sprintf("需要 %d MiB，可分配 %d MiB", d.memory, i.Available)
	}
	return ""
}

func (h *Hub) checkDisk(n string, s *Spec) error {
	if n == "" || n == localNode || s.Kind != "vm" {
		return h.resolveDisk(s)
	}
	if !diskName.MatchString(s.Image) {
		return errors.New("无效的虚拟机磁盘")
	}
	host := h.node(n)
	if host == nil {
		return errors.New("节点未配置")
	}
	h.metrics.RLock()
	defer h.metrics.RUnlock()
	for _, disk := range host.status.Disks {
		if disk.Name != s.Image {
			continue
		}
		s.Firmware = cmp.Or(s.Firmware, disk.Firmware, "bios")
		if disk.Firmware != "" && (s.Firmware != disk.Firmware || s.OS != disk.OS) {
			return fmt.Errorf("基盘 %s 需要 Windows 与 UEFI", s.Image)
		}
		return nil
	}
	return fmt.Errorf("节点 %s 未找到基盘 %s", n, s.Image)
}

// 在 change 锁内决定落点并登记 creating。并发申请能看到此前登记、尚未启动的机器。
func (h *Hub) place(ctx context.Context, e *Environment) error {
	preferred := e.RequestedNode
	var selected []string
	if preferred != "" {
		selected = []string{preferred}
	}
	rows, err := h.inventory(ctx, selected...)
	if err != nil {
		return err
	}
	original := e.Machines
	required := need(original)
	var chosen *inventory
	var problems []string
	for _, row := range rows {
		ms := slices.Clone(original)
		var invalid error
		for i := range ms {
			if invalid = h.checkDisk(row.Name, &ms[i].Spec); invalid != nil {
				break
			}
		}
		if invalid != nil {
			problems = append(problems, invalid.Error())
			continue
		}
		if required.vms > 0 && row.vmIssue != "" {
			problems = append(problems, row.vmIssue)
			continue
		}
		reason := row.shortage(required)
		if chosen != nil {
			// 能立即运行时选余量最大的节点。都需要等待时优先显示在线节点的原因。
			if e.QueueReason == "" && (reason != "" || row.Available <= chosen.Available) {
				continue
			}
			if reason != "" && (chosen.Issue == "" || row.Issue != "") {
				continue
			}
		}
		chosen = &row
		e.Node, e.Machines, e.QueueReason = row.Name, ms, reason
	}
	if chosen == nil {
		if len(problems) > 0 {
			return errors.New(strings.Join(problems, "，"))
		}
		return errors.New("未配置指定的宿主机")
	}
	e.Phase = "creating"
	if e.QueueReason != "" {
		e.Machines = original
		e.Phase = "queued"
	}
	return nil
}

// 对现有机器的操作不隐式迁移任务，资源不足时保留现场并给出原因。
func (h *Hub) checkStart(ctx context.Context, e Environment, role string) error {
	rows, err := h.inventory(ctx, cmp.Or(e.Node, localNode))
	if err != nil {
		return err
	}
	row := rows[0]
	var d demand
	if role == "*" {
		d = need(e.Machines)
		held := row.reserved[e.ID]
		d.memory -= held.memory
		d.vms -= held.vms
	} else {
		for _, a := range e.Machines {
			if a.Role != role {
				continue
			}
			if !slices.ContainsFunc(row.machines, func(m Instance) bool { return a.ID == m.ID && (m.State == "running" || m.State == "paused") }) {
				d.add(a.Spec)
			}
		}
	}
	if reason := row.shortage(d); reason != "" {
		return shortageError(reason)
	}
	return nil
}

func (h *Hub) resources(ctx context.Context) ([]NodeStatus, error) {
	rows, err := h.inventory(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]NodeStatus, 0, len(rows))
	for _, row := range rows {
		s := row.NodeStatus
		s.History = nil
		out = append(out, s)
	}
	return out, nil
}
