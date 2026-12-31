package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"time"
)

type nodeLimits struct {
	Reserve         int     `json:"reserve_mib"`
	MaxVMs          int     `json:"max_vms"`
	PressurePercent float64 `json:"pressure_percent"`
}

func (l nodeLimits) validate() error {
	switch {
	case l.Reserve < 0 || l.Reserve > math.MaxInt32:
		return errors.New("系统预留内存必须是 0 到 2147483647 之间的整数，单位为 MiB")
	case l.MaxVMs < 0 || l.MaxVMs > math.MaxInt32:
		return errors.New("虚拟机上限必须是 0 到 2147483647 之间的整数")
	case !(l.PressurePercent >= 0.01 && l.PressurePercent <= 100):
		return errors.New("内存压力阈值应在 0.01% 到 100% 之间")
	}
	return nil
}

func limits() (nodeLimits, int, error) {
	l := nodeLimits{Reserve: 4096, MaxVMs: 2, PressurePercent: 1}
	lease := 480
	for key, dst := range map[string]*int{
		"DEVHUB_RESERVE_MIB": &l.Reserve, "DEVHUB_MAX_VMS": &l.MaxVMs, "DEVHUB_LEASE_MINUTES": &lease,
	} {
		if raw := os.Getenv(key); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 0 || v > math.MaxInt32 || key == "DEVHUB_LEASE_MINUTES" && v > 525600 {
				return l, 0, fmt.Errorf("%s 配置无效", key)
			}
			*dst = v
		}
	}
	if raw := os.Getenv("DEVHUB_PRESSURE_PERCENT"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return l, 0, errors.New("DEVHUB_PRESSURE_PERCENT 应填写百分比数值")
		}
		l.PressurePercent = v
	}
	return l, lease, l.validate()
}

// 未指定的参数始终跟随部署配置。显式的 0 和未设置含义不同。
type nodeOverrides struct {
	Accel           *string  `json:"accel,omitempty"`
	Reserve         *int     `json:"reserve_mib,omitempty"`
	MaxVMs          *int     `json:"max_vms,omitempty"`
	PressurePercent *float64 `json:"pressure_percent,omitempty"`
}

func (o nodeOverrides) resolve(base nodeLimits) nodeLimits {
	if o.Reserve != nil {
		base.Reserve = *o.Reserve
	}
	if o.MaxVMs != nil {
		base.MaxVMs = *o.MaxVMs
	}
	if o.PressurePercent != nil {
		base.PressurePercent = *o.PressurePercent
	}
	return base
}

func (n *node) apply(o nodeOverrides) {
	n.status.nodeLimits = o.resolve(n.defaults)
	n.accelOverride = o.Accel
	n.status.Accel = n.defaultAccel
	if o.Accel != nil {
		n.status.Accel = *o.Accel
	}
}

func (h *Hub) acceleration(name string) string {
	n := h.node(name)
	h.metrics.RLock()
	defer h.metrics.RUnlock()
	return n.status.Accel
}

// 节点预算与全局租期一起保存，一次修改只写一次数据库。
type scheduling struct {
	Nodes map[string]nodeOverrides `json:"nodes"`
	Lease *int                     `json:"default_lease_minutes,omitempty"`
}

func (h *Hub) readSettings() (scheduling, error) {
	cfg := scheduling{Nodes: map[string]nodeOverrides{}}
	var raw []byte
	if err := h.db.QueryRow("SELECT body FROM scheduling WHERE id=1").Scan(&raw); err != nil {
		return cfg, err
	}
	err := json.Unmarshal(raw, &cfg)
	return cfg, err
}

func (h *Hub) loadSettings() error {
	cfg, err := h.readSettings()
	if err != nil {
		return err
	}
	if cfg.Lease != nil {
		h.lease = *cfg.Lease
	}
	for name, n := range h.nodes {
		n.apply(cfg.Nodes[name])
		if err := n.status.nodeLimits.validate(); err != nil {
			return fmt.Errorf("节点 %s，%w", name, err)
		}
	}
	return nil
}

type schedulingFields struct {
	nodeOverrides
	Lease *int `json:"default_lease_minutes,omitempty"`
}

func (h *Hub) nodeSettings(w http.ResponseWriter, r *http.Request) {
	if !actor(r.Context()).admin() {
		send(w, nil, denied)
		return
	}
	var patch []byte
	if r.Method == http.MethodPatch {
		body, err := io.ReadAll(r.Body)
		patch = bytes.TrimSpace(body)
		if err != nil || len(patch) == 0 || patch[0] != '{' || !json.Valid(patch) {
			send(w, nil, errors.New("请提交包含调度参数的 JSON 对象"))
			return
		}
		h.change.Lock()
		defer h.change.Unlock()
	}
	n := h.node(r.PathValue("node"))
	if n == nil {
		send(w, nil, errors.New("未配置指定的宿主机"))
		return
	}
	h.metrics.RLock()
	defaults := struct {
		nodeLimits
		Lease int    `json:"default_lease_minutes"`
		Accel string `json:"accel"`
	}{n.defaults, h.leaseDefault, n.defaultAccel}
	h.metrics.RUnlock()
	fields, err := h.settingsFor(r.Context(), n, patch)
	send(w, map[string]any{"defaults": defaults, "overrides": fields}, err)
}

func (h *Hub) settingsFor(ctx context.Context, n *node, patch []byte) (schedulingFields, error) {
	cfg, err := h.readSettings()
	if err != nil {
		return schedulingFields{}, err
	}
	name := n.status.Name
	fields := schedulingFields{cfg.Nodes[name], cfg.Lease}
	if patch == nil {
		return fields, nil
	}

	// 以已保存的值为起点。缺省字段不变，显式传 null 恢复部署默认值。
	dec := json.NewDecoder(bytes.NewReader(patch))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fields); err != nil {
		return fields, errors.New("请核对调度参数，内存、台数和租期需要填写整数")
	}
	if fields.Accel != nil && *fields.Accel != "kvm" && *fields.Accel != "tcg" {
		return fields, errors.New("虚拟机加速方式应为 kvm 或 tcg")
	}
	if err := fields.resolve(n.defaults).validate(); err != nil {
		return fields, err
	}
	lease := h.leaseDefault
	if fields.Lease != nil {
		lease = *fields.Lease
	}
	if lease < 0 || lease > 525600 {
		return fields, errors.New("默认租期应在 0 到 525600 分钟之间")
	}
	if fields.nodeOverrides == (nodeOverrides{}) {
		delete(cfg.Nodes, name)
	} else {
		cfg.Nodes[name] = fields.nodeOverrides
	}
	cfg.Lease = fields.Lease
	b, err := json.Marshal(cfg)
	if err != nil {
		return fields, err
	}
	if _, err = h.db.ExecContext(ctx, "UPDATE scheduling SET body=? WHERE id=1", string(b)); err != nil {
		return fields, err
	}

	// 保存成功后再发布。分配流程与此处共用 change 锁，采样和状态读取使用 metrics 锁。
	h.metrics.Lock()
	n.apply(fields.nodeOverrides)
	h.lease = lease
	h.metrics.Unlock()
	h.record(Event{At: time.Now(), Name: name, Node: name, Source: actor(ctx).Name, Action: "更新调度设置"})
	select {
	case h.reschedule <- struct{}{}:
	default:
	}
	return fields, nil
}
