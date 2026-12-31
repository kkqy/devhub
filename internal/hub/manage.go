package hub

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

type Create struct {
	Name         string `json:"name" jsonschema:"任务名，用于识别这套独立环境"`
	Template     string `json:"template,omitempty" jsonschema:"环境模板 ID，例如 linux、desktop 或 backend"`
	Machines     []Spec `json:"machines,omitempty" jsonschema:"自定义机器列表，与模板二选一"`
	Project      string `json:"project,omitempty"`
	TaskID       string `json:"task_id,omitempty" jsonschema:"同一用户及项目下的稳定任务 ID，重复申请返回已有环境"`
	Node         string `json:"node,omitempty" jsonschema:"宿主机名称，留空自动选择"`
	LeaseMinutes int    `json:"lease_minutes,omitzero" jsonschema:"从分配开始计时，过期只关机"`
	Pinned       bool   `json:"pinned,omitzero" jsonschema:"固定环境，不自动关机"`
	Snapshot     string `json:"snapshot,omitempty" jsonschema:"从已有快照创建副本，与模板和自定义列表互斥"`
}

func (h *Hub) Acquire(in Create, source string) (Environment, error) {
	return h.acquire(context.Background(), in, source)
}

func (h *Hub) acquire(ctx context.Context, in Create, source string) (Environment, error) {
	now := time.Now()
	user := actor(ctx)
	e := Environment{ID: "env-" + strings.ToLower(rand.Text()[:10]), Created: now, LastActive: now, Name: strings.TrimSpace(in.Name), Template: in.Template, Source: source,
		Owner: user.Name, Project: strings.TrimSpace(in.Project), TaskID: strings.TrimSpace(in.TaskID), RequestedNode: in.Node, LeaseMinutes: in.LeaseMinutes, Pinned: in.Pinned, Snapshot: in.Snapshot}
	if !user.admin() {
		e.Project = cmp.Or(e.Project, user.Project)
	}
	if !user.canUse(e) {
		return e, denied
	}
	if e.Name == "" {
		return e, errors.New("请输入任务名称")
	}
	if e.LeaseMinutes < 0 || e.LeaseMinutes > 525600 {
		return e, errors.New("租约不能为负数或超过一年")
	}
	h.change.Lock()
	defer h.change.Unlock()
	e.LeaseMinutes = cmp.Or(e.LeaseMinutes, h.lease)
	if in.Snapshot != "" {
		if in.Template != "" || len(in.Machines) > 0 {
			return e, errors.New("请仅指定快照")
		}
		snapshot, err := h.snapshot(ctx, in.Snapshot)
		if err != nil {
			return e, err
		}
		if in.Node != "" && in.Node != snapshot.Node {
			return e, errors.New("快照副本只能在原宿主机创建")
		}
		in.Machines = snapshot.Machines
		if snapshot.Stage != "ready" {
			return e, errors.New("快照尚未就绪")
		}
		e.RequestedNode = snapshot.Node
		if user.admin() && e.Project == "" {
			e.Project = snapshot.Project
		}
	}
	if e.TaskID != "" {
		envs, err := readRows[Environment](h.db, "SELECT body FROM environments")
		if err != nil {
			return e, err
		}
		for _, old := range envs {
			if old.Project == e.Project && old.TaskID == e.TaskID && old.Owner == e.Owner {
				return old, nil
			}
		}
	}
	if in.Template != "" {
		if len(in.Machines) > 0 {
			return e, errors.New("模板和自定义机器只能选一种")
		}
		templates := h.listTemplates()
		i := slices.IndexFunc(templates, func(t Template) bool { return t.ID == in.Template })
		if i < 0 {
			return e, errors.New("找不到环境模板")
		}
		in.Machines = templates[i].Machines
	}
	in.Machines = slices.Clone(in.Machines)
	if err := prepareSpecs(in.Machines); err != nil {
		return e, err
	}
	for _, s := range in.Machines {
		e.Machines = append(e.Machines, Allocation{Spec: s, Restored: e.Snapshot != ""})
	}
	if err := h.place(ctx, &e); err != nil {
		return e, err
	}
	err := h.begin(&e)
	return e, err
}

func (e *Environment) setExpiry(now time.Time) {
	e.LastActive = now
	e.ExpiresAt = time.Time{}
	if !e.Pinned && e.LeaseMinutes > 0 {
		e.ExpiresAt = now.Add(time.Duration(e.LeaseMinutes) * time.Minute)
	}
}

func (h *Hub) begin(e *Environment) error {
	e.ExpiresAt = time.Time{}
	if e.Phase == "creating" {
		e.setExpiry(time.Now())
	}
	if err := h.save(*e); err != nil {
		return err
	}
	if e.Phase != "queued" {
		h.run(*e, e.Source, "创建环境", h.provision)
	}
	return nil
}

// 后台操作持久化中间状态。取消只适用于首次创建，保留已有测试数据。
func (h *Hub) run(e Environment, source, action string, job func(context.Context, *Environment) error) {
	e.Machines = slices.Clone(e.Machines)
	ctx, cancel := context.WithCancel(context.Background())
	creating := e.Phase == "creating"
	if creating {
		h.creating[e.ID] = cancel
	}
	h.jobs.Go(func() {
		defer cancel()
		event := Event{Source: source, Name: e.Name, Owner: e.Owner, Environment: e.ID, Node: e.Node, Action: action}
		err := job(ctx, &e)
		if creating {
			h.change.Lock()
			delete(h.creating, e.ID)
			h.change.Unlock()
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			if err != nil {
				// 只回收本次登记过的机器和网络，不影响重置前已有的其他环境。
				if cleanErr := h.remove(context.Background(), &e); cleanErr != nil {
					err = fmt.Errorf("%w，回收未完成，%v", err, cleanErr)
				} else if ctx.Err() != nil {
					e.Phase = "cancelled"
					event.Action = "取消创建"
					err = nil
				}
			}
		}
		e.Pending = ""
		if err == nil && e.Phase == "releasing" {
			_, err = h.db.Exec("DELETE FROM environments WHERE id=?", e.ID)
		} else if err == nil {
			if e.Phase != "expired" && e.Phase != "cancelled" {
				e.Phase = "active"
			}
			e.Problem = ""
			err = h.save(e)
		}
		if err != nil {
			e.Phase, e.Problem = "failed", err.Error()
			event.Error = err.Error()
			if saveErr := h.save(e); saveErr != nil {
				event.Error += " · " + saveErr.Error()
			}
		}
		event.At = time.Now()
		h.record(event)
	})
}

func (h *Hub) provision(ctx context.Context, e *Environment) error {
	n := h.node(e.Node)
	if n == nil {
		return errors.New("原宿主机未配置")
	}
	network, err := n.Network(ctx, e.ID)
	if err != nil {
		return err
	}
	e.Network = network
	if err = h.save(*e); err != nil {
		return err
	}
	for i := range e.Machines {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err = h.spawn(ctx, e, i); err != nil {
			return err
		}
	}
	if !h.demo {
		for _, a := range e.Machines {
			if a.Init == "" || a.Restored {
				continue
			}
			if err := h.initialize(ctx, *e, a); err != nil {
				return fmt.Errorf("%s 初始化失败，%w", a.Role, err)
			}
		}
	}
	return nil
}

func (h *Hub) spawn(ctx context.Context, e *Environment, i int) error {
	a := &e.Machines[i]
	n := h.node(e.Node)
	var id string
	var err error
	if a.Restored {
		id, err = h.spawnSnapshot(ctx, *e, *a)
	} else {
		spec := a.Spec
		if spec.Kind == "vm" {
			spec.accel = h.acceleration(e.Node)
		}
		id, err = n.Create(ctx, e.ID, spec)
	}
	a.ID = id
	if saveErr := h.save(*e); saveErr != nil {
		return saveErr
	}
	if err == nil {
		err = n.Action(ctx, id, "start")
	}
	if err != nil {
		return fmt.Errorf("%s 启动失败，%w", a.Role, err)
	}
	return nil
}

func (h *Hub) Modify(id, op, source string, add *Spec) (Environment, error) {
	return h.modify(context.Background(), id, op, source, add)
}
func (h *Hub) modify(ctx context.Context, id, op, source string, add *Spec) (Environment, error) {
	h.change.Lock()
	defer h.change.Unlock()
	e, err := h.permitted(ctx, id, true)
	if err != nil {
		return e, err
	}
	if op == "cancel" {
		if cancel := h.creating[id]; cancel != nil {
			cancel()
			return e, nil
		}
		if e.Phase != "queued" {
			return e, errors.New("仅排队中或正在创建的环境可以取消")
		}
		e.Phase, e.QueueReason = "cancelled", ""
		return e, h.save(e)
	}
	if (e.Phase == "queued" || e.Phase == "cancelled") && op == "release" {
		_, err = h.db.Exec("DELETE FROM environments WHERE id=?", id)
		return e, err
	}
	if !slices.Contains([]string{"active", "failed", "expired", "cancelled"}, e.Phase) {
		return e, busyEnv
	}
	if op == "retry" {
		if e.Phase != "failed" && e.Phase != "cancelled" || e.Network != "" || slices.ContainsFunc(e.Machines, func(a Allocation) bool { return a.ID != "" }) {
			return e, errors.New("只能重试没有遗留资源的创建任务")
		}
		e.Problem, e.Source = "", source
		if err = h.place(ctx, &e); err != nil {
			return e, err
		}
		err = h.begin(&e)
		return e, err
	}
	if e.Phase == "cancelled" {
		return e, errors.New("请重试或释放已取消的环境")
	}
	n := h.node(e.Node)
	if n == nil {
		return e, errors.New("原宿主机未配置")
	}
	var job func(context.Context, *Environment) error
	var label string
	switch op {
	case "add":
		if add == nil {
			return e, errors.New("请填写机器信息")
		}
		if e.Phase != "active" {
			return e, errors.New("请先恢复环境")
		}
		if err = add.prepare(); err != nil {
			return e, err
		}
		if err = h.checkDisk(e.Node, add); err != nil {
			return e, err
		}
		if slices.ContainsFunc(e.Machines, func(a Allocation) bool { return a.Role == add.Role }) {
			return e, errors.New("该角色名已存在")
		}
		e.Machines = append(e.Machines, Allocation{Spec: *add})
		if err = h.checkStart(ctx, e, add.Role); err != nil {
			return e, err
		}
		e.Pending, e.Phase, label = add.Role, "changing", "添加机器"
		job = func(ctx context.Context, e *Environment) error {
			i := len(e.Machines) - 1
			err := h.spawn(ctx, e, i)
			a := e.Machines[i]
			if err == nil && a.Init != "" && !h.demo {
				err = h.initialize(ctx, *e, a)
			}
			if err != nil {
				if a.ID != "" {
					if clean := n.Action(ctx, a.ID, "delete"); clean != nil {
						return errors.Join(err, clean)
					}
				}
				e.Machines = e.Machines[:i]
			}
			return err
		}
	case "release", "reset":
		e.Phase, label = "releasing", "释放环境"
		if op == "reset" {
			for i := range e.Machines {
				if err = h.checkDisk(e.Node, &e.Machines[i].Spec); err != nil {
					return e, err
				}
			}
			if err = h.checkStart(ctx, e, "*"); err != nil {
				return e, err
			}
			e.Phase, label = "resetting", "重置环境"
			e.setExpiry(time.Now())
		}
		job = func(ctx context.Context, e *Environment) error {
			if err := h.remove(ctx, e); err != nil {
				return err
			}
			if op == "reset" {
				return h.provision(ctx, e)
			}
			return nil
		}
	case "stop", "start":
		if e.Network == "" {
			return e, errors.New("环境尚未创建，请重试或释放")
		}
		if op == "start" {
			if err = h.checkStart(ctx, e, "*"); err != nil {
				return e, err
			}
			e.Pending, label = "*", "启动环境"
			e.setExpiry(time.Now())
		} else {
			label = "停止环境"
		}
		e.Phase = "changing"
		job = func(ctx context.Context, e *Environment) error { return h.switchAll(ctx, *e, op) }
	default:
		return e, errors.New("不支持该环境操作")
	}
	e.Problem = ""
	if err = h.save(e); err != nil {
		return e, err
	}
	h.run(e, source, label, job)
	return e, nil
}

func (h *Hub) switchAll(ctx context.Context, e Environment, op string) error {
	n := h.node(e.Node)
	ms, err := n.List(ctx)
	if err != nil {
		return err
	}
	ms = slices.DeleteFunc(ms, func(m Instance) bool { _, ok := owner(m, e); return !ok })
	if op == "start" && len(ms) != len(e.Machines) {
		return errors.New("部分机器已缺失，请检查后重置或释放环境")
	}
	var errs []error
	for _, m := range ms {
		if m.State == "paused" {
			if err = n.Action(ctx, m.ID, "unpause"); err != nil {
				errs = append(errs, err)
				continue
			}
			m.State = "running"
		}
		if (op == "start") == (m.State == "running") {
			continue
		}
		if err = n.Action(ctx, m.ID, op); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *Hub) remove(ctx context.Context, e *Environment) error {
	n := h.node(e.Node)
	if n == nil {
		return errors.New("原宿主机未配置")
	}
	ms, err := n.List(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if _, ok := owner(m, *e); !ok {
			continue
		}
		if err = n.Action(ctx, m.ID, "delete"); err != nil {
			return err
		}
	}
	if e.Network != "" {
		if err = n.RemoveNetwork(ctx, e.Network, e.ID); err != nil {
			return err
		}
	}
	for i := range e.Machines {
		e.Machines[i].ID = ""
	}
	e.Network = ""
	return nil
}

func (h *Hub) resolve(ctx context.Context, ref string) (Instance, Environment, error) {
	id, role, byRole := strings.Cut(ref, "/")
	if !byRole {
		err := h.db.QueryRow(`SELECT e.id FROM environments e,json_each(e.body,'$.machines') a WHERE json_extract(a.value,'$.id')=? LIMIT 1`, ref).Scan(&id)
		if err != nil {
			return Instance{}, Environment{}, missingMachine
		}
	}
	e, err := h.permitted(ctx, id, true)
	if err != nil {
		if errors.Is(err, denied) {
			return Instance{}, Environment{}, denied
		}
		return Instance{}, Environment{}, missingMachine
	}
	if !slices.Contains([]string{"active", "failed", "expired"}, e.Phase) {
		return Instance{}, e, busyEnv
	}
	n := h.node(e.Node)
	if n == nil {
		return Instance{}, e, errors.New("原宿主机未配置")
	}
	ms, err := n.List(ctx)
	if err != nil {
		return Instance{}, e, err
	}
	for _, m := range ms {
		if (byRole && m.Role != role) || (!byRole && m.ID != ref) {
			continue
		}
		if a, ok := owner(m, e); ok {
			m.Worker, m.OS, m.Node = !a.Native, a.OS, e.Node
			return m, e, nil
		}
	}
	return Instance{}, e, missingMachine
}
func (h *Hub) Act(ctx context.Context, ref, action, source string) error {
	label := map[string]string{"start": "启动机器", "stop": "停止机器", "restart": "重启机器", "pause": "暂停机器", "unpause": "恢复运行", "delete": "移除机器"}[action]
	if label == "" {
		return errors.New("不支持该操作")
	}
	h.change.Lock()
	defer h.change.Unlock()
	m, e, err := h.resolve(ctx, ref)
	if err != nil {
		return err
	}
	if action == "delete" && len(e.Machines) == 1 {
		return errors.New("这是环境内最后一台机器，请直接释放环境")
	}
	if action == "start" || action == "restart" || action == "unpause" {
		if err = h.checkStart(ctx, e, m.Role); err != nil {
			return err
		}
		e.Pending = m.Role
		if e.Phase == "expired" || !e.ExpiresAt.IsZero() && e.ExpiresAt.Before(time.Now()) {
			e.setExpiry(time.Now())
		}
	}
	e.Phase = "changing"
	if err = h.save(e); err != nil {
		return err
	}
	h.run(e, source, label+" · "+m.Role, func(ctx context.Context, e *Environment) error {
		if err := h.node(e.Node).Action(ctx, m.ID, action); err != nil {
			return err
		}
		if action == "delete" {
			e.Machines = slices.DeleteFunc(e.Machines, func(a Allocation) bool { return a.ID == m.ID })
		}
		return nil
	})
	return nil
}

func (h *Hub) Logs(ctx context.Context, ref string, n int) (string, error) {
	m, _, err := h.resolve(ctx, ref)
	if err != nil {
		return "", err
	}
	return h.node(m.Node).Logs(ctx, m.ID, n)
}

func (h *Hub) Request(ctx context.Context, ref, op, path string, body io.Reader, out io.Writer) error {
	m, e, err := h.resolve(ctx, ref)
	if err != nil {
		return err
	}
	if m.State != "running" {
		return stoppedMachine
	}
	if !m.Worker {
		return noWorker
	}
	if slices.Contains([]string{"mouse", "keyboard", "type_text", "ui", "window", "clipboard", "display"}, op) {
		if v, ok := h.sessions.Load(m.ID); ok {
			session := v.(*consoleSession)
			session.mu.Lock()
			active := time.Now().Before(session.expires)
			session.mu.Unlock()
			if active {
				return busyDesktop
			}
		}
	}
	if time.Since(e.LastActive) > time.Minute {
		_, _ = h.db.Exec(`UPDATE environments SET body=json_set(body,'$.last_active',?) WHERE id=?`, time.Now().Format(time.RFC3339Nano), e.ID)
	}
	return h.node(e.Node).Request(ctx, m.ID, op, path, body, out)
}
