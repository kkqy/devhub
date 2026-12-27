package hub

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

type cpuCount struct{ Busy, Total uint64 }

func (c cpuCount) percent(old cpuCount, cores int) *float64 {
	if old.Total == 0 || c.Total <= old.Total || c.Busy < old.Busy {
		return nil
	}
	v := 100 * float64(c.Busy-old.Busy) * float64(cores) / float64(c.Total-old.Total)
	return &v
}

func readHost(h *Host) cpuCount {
	var c cpuCount
	stat, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(stat), "\n")
	fields := strings.Fields(line)
	// guest 时间已经计入 user 和 nice。
	for i := 1; i < len(fields) && i <= 8; i++ {
		n, _ := strconv.ParseUint(fields[i], 10, 64)
		c.Total += n
		if i != 4 && i != 5 {
			c.Busy += n
		}
	}
	mem, _ := os.ReadFile("/proc/meminfo")
	var available uint64
	for line := range strings.SplitSeq(string(mem), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fmt.Sscanf(line, "MemTotal: %d", &h.Total)
			h.Total *= 1024
		}
		if strings.HasPrefix(line, "MemAvailable:") {
			fmt.Sscanf(line, "MemAvailable: %d", &available)
			available *= 1024
		}
	}
	// 缺少 MemAvailable 或已经耗尽时，不把整机容量误报为可用。
	h.Memory = h.Total
	if available <= h.Total {
		h.Memory -= available
	}
	if psi, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		for line := range strings.SplitSeq(string(psi), "\n") {
			if strings.HasPrefix(line, "full avg10=") {
				fmt.Sscanf(line, "full avg10=%f", &h.Pressure)
			}
		}
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(".", &fs) == nil {
		h.Capacity = fs.Blocks * uint64(fs.Bsize)
		h.Disk = (fs.Blocks - fs.Bfree) * uint64(fs.Bsize)
	}
	_, err := os.Stat("/sys/class/misc/kvm")
	h.KVM = err == nil
	return c
}

func (d *Docker) Metrics(ctx context.Context, nodes []Instance) (Host, error) {
	var info struct {
		Name, ServerVersion, OperatingSystem string
		NCPU                                 int
		MemTotal                             uint64
	}
	if err := d.api(ctx, "GET", "/info", nil, &info); err != nil {
		return Host{}, err
	}
	host := Host{Name: info.Name, Version: info.ServerVersion, Platform: info.OperatingSystem, Cores: info.NCPU, Total: info.MemTotal}
	cpu := readHost(&host)
	host.CPU = cpu.percent(d.cpu, 1)
	d.cpu = cpu
	counts := make([]cpuCount, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		if n.State != "running" {
			continue
		}
		wg.Go(func() {
			var s struct {
				CPU struct {
					Usage struct {
						Total uint64 `json:"total_usage"`
					} `json:"cpu_usage"`
					System uint64 `json:"system_cpu_usage"`
					Online int    `json:"online_cpus"`
				} `json:"cpu_stats"`
				Memory struct {
					Usage, Limit uint64
					Stats        map[string]uint64
				} `json:"memory_stats"`
				Networks map[string]struct {
					RX uint64 `json:"rx_bytes"`
					TX uint64 `json:"tx_bytes"`
				}
			}
			if err := d.api(ctx, "GET", "/containers/"+n.ID+"/stats?stream=false&one-shot=true", nil, &s); err != nil {
				return
			}
			counts[i] = cpuCount{s.CPU.Usage.Total, s.CPU.System}
			nodes[i].CPU = counts[i].percent(d.counters[n.ID], max(1, s.CPU.Online))
			cache := s.Memory.Stats["inactive_file"]
			if n, ok := s.Memory.Stats["total_inactive_file"]; ok {
				cache = n
			}
			nodes[i].Memory = s.Memory.Usage - min(cache, s.Memory.Usage)
			nodes[i].Limit = s.Memory.Limit
			for _, network := range s.Networks {
				nodes[i].RX += network.RX
				nodes[i].TX += network.TX
			}
		})
	}
	wg.Wait()
	d.counters = map[string]cpuCount{}
	for i, n := range nodes {
		d.counters[n.ID] = counts[i]
	}
	return host, nil
}

// 可写层大小的查询可能触发目录遍历。仅在用户查看单台机器时向 Docker 请求。
func (d *Docker) writableSize(ctx context.Context, id string) (uint64, error) {
	var info struct{ SizeRw uint64 }
	err := d.api(ctx, "GET", "/containers/"+id+"/json?size=true", nil, &info)
	return info.SizeRw, err
}

func (h *Hub) usage(ctx context.Context, ref string) (Instance, error) {
	m, e, err := h.resolve(ctx, ref)
	if err != nil {
		return Instance{}, err
	}
	n := h.node(m.Node)
	if d, ok := n.Engine.(interface {
		writableSize(context.Context, string) (uint64, error)
	}); ok {
		m.Disk, err = d.writableSize(ctx, m.ID)
		if err != nil {
			return Instance{}, err
		}
	}
	h.metrics.RLock()
	m.Sample = n.samples[m.ID]
	m.History = n.trends[m.ID]
	h.metrics.RUnlock()
	a, _ := owner(m, e)
	m.describe(a)
	return m, nil
}
