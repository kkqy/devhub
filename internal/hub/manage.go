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
	Name     string `json:"name" jsonschema:"任务名，用于识别这套独立环境"`
	Template string `json:"template,omitempty" jsonschema:"环境模板 ID，例如 linux、desktop 或 backend"`
	Machines []Spec `json:"machines,omitempty" jsonschema:"自定义机器列表，与模板二选一"`
}

func (h *Hub) Acquire(in Create, source string) (Environment, error) {
	e := Environment{ID: "env-" + strings.ToLower(rand.Text()[:10]), Created: time.Now(), Name: strings.TrimSpace(in.Name), Template: in.Template, Phase: "creating"}
	if e.Name == "" {
		return e, errors.New("请输入任务名称")
	}
	if in.Template != "" {
		if len(in.Machines) > 0 {
			return e, errors.New("模板和自定义机器只能选一种")
		}
		i := slices.IndexFunc(h.templates, func(t Template) bool { return t.ID == in.Template })
		if i < 0 {
			return e, errors.New("找不到环境模板")
		}
		in.Machines = slices.Clone(h.templates[i].Machines)
	}
	if err := prepareSpecs(in.Machines); err != nil {
		return e, err
	}
	h.change.Lock()
	defer h.change.Unlock()
	for _, s := range in.Machines {
		if err := h.resolveDisk(&s); err != nil {
			return e, err
		}
		e.Machines = append(e.Machines, Allocation{Spec: s})
	}
	if err := h.save(e); err != nil {
		return e, err
	}
	h.run(e, source, "创建环境", h.provision)
	return e, nil
}

// 拉取镜像和启动虚拟机可能比一次 HTTP 请求更久。状态保存在环境记录里。
func (h *Hub) run(e Environment, source, action string, job func(context.Context, *Environment) error) {
	e.Machines = slices.Clone(e.Machines)
	h.jobs.Go(func() {
		ctx := context.Background()
		event := Event{Source: source, Name: e.Name, Action: action}
		err := job(ctx, &e)
		if err == nil && e.Phase == "releasing" {
			_, err = h.db.Exec("DELETE FROM environments WHERE id=?", e.ID)
		} else if err == nil {
			e.Phase, e.Problem = "active", ""
			err = h.save(e)
		}
		if err != nil {
			e.Phase, e.Problem = "failed", err.Error()
			event.Error = err.Error()
			if err := h.save(e); err != nil {
				event.Error += " · " + err.Error()
			}
		}
		event.At = time.Now()
		h.record(event)
	})
}

func (h *Hub) provision(ctx context.Context, e *Environment) error {
	network, err := h.engine.Network(ctx, e.ID)
	if err != nil {
		return err
	}
	e.Network = network
	if err := h.save(*e); err != nil {
		return err
	}
	for i := range e.Machines {
		if err := h.spawn(ctx, e, i); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) spawn(ctx context.Context, e *Environment, i int) error {
	a := &e.Machines[i]
	id, err := h.engine.Create(ctx, e.ID, a.Spec)
	a.ID = id
	if saveErr := h.save(*e); saveErr != nil {
		return saveErr
	}
	if err == nil {
		err = h.engine.Action(ctx, id, "start")
	}
	if err != nil {
		return fmt.Errorf("%s 启动失败，%w", a.Role, err)
	}
	return nil
}

func (h *Hub) Modify(id, op, source string, add *Spec) (Environment, error) {
	h.change.Lock()
	defer h.change.Unlock()
	e, err := h.get(id)
	if err != nil {
		return e, err
	}
	if e.Phase != "active" && e.Phase != "failed" {
		return e, errors.New("环境正在变更，请等待操作结束")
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
		if err := add.prepare(); err != nil {
			return e, err
		}
		if err := h.resolveDisk(add); err != nil {
			return e, err
		}
		if slices.ContainsFunc(e.Machines, func(a Allocation) bool { return a.Role == add.Role }) {
			return e, errors.New("该角色名已存在")
		}
		e.Machines = append(e.Machines, Allocation{Spec: *add})
		e.Phase, label = "changing", "添加机器"
		job = func(ctx context.Context, e *Environment) error { return h.spawn(ctx, e, len(e.Machines)-1) }
	case "release", "reset":
		e.Phase, label = "releasing", "释放环境"
		if op == "reset" {
			e.Phase, label = "resetting", "重置环境"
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
	default:
		return e, errors.New("不支持该环境操作")
	}
	e.Problem = ""
	if err := h.save(e); err != nil {
		return e, err
	}
	h.run(e, source, label, job)
	return e, nil
}

func (h *Hub) remove(ctx context.Context, e *Environment) error {
	nodes, err := h.engine.List(ctx)
	if err != nil {
		return err
	}
	for _, m := range nodes {
		if _, ok := owner(m, *e); !ok {
			continue
		}
		if err := h.engine.Action(ctx, m.ID, "delete"); err != nil {
			return err
		}
	}
	if e.Network != "" {
		if err := h.engine.RemoveNetwork(ctx, e.Network, e.ID); err != nil {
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
	fail := errors.New("只能操作属于 DevHub 的机器，请核对环境和机器标识")
	list, err := h.engine.List(ctx)
	if err != nil {
		return Instance{}, Environment{}, err
	}
	for _, m := range list {
		if m.Environment == "" || (m.ID != ref && m.Environment+"/"+m.Role != ref) {
			continue
		}
		e, err := h.get(m.Environment)
		if err != nil {
			continue
		}
		a, ok := owner(m, e)
		if !ok {
			continue
		}
		m.Worker = !a.Native
		if e.Phase != "active" && e.Phase != "failed" {
			return m, e, errors.New("环境正在变更")
		}
		return m, e, nil
	}
	return Instance{}, Environment{}, fail
}

func (h *Hub) Act(ctx context.Context, ref, action, source string) error {
	label := map[string]string{"start": "启动机器", "stop": "停止机器", "restart": "重启机器", "pause": "暂停机器", "unpause": "恢复运行", "delete": "移除机器"}[action]
	if label == "" {
		return errors.New("不支持该操作")
	}
	h.change.Lock()
	m, e, err := h.resolve(ctx, ref)
	if err == nil && action == "delete" && len(e.Machines) == 1 {
		err = errors.New("这是环境内最后一台机器，请直接释放环境")
	}
	if err != nil {
		h.change.Unlock()
		return err
	}
	e.Phase = "changing"
	err = h.save(e)
	h.change.Unlock()
	if err != nil {
		return err
	}
	h.run(e, source, label+" · "+cmp.Or(m.Role, m.Name), func(ctx context.Context, e *Environment) error {
		if err := h.engine.Action(ctx, m.ID, action); err != nil {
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
	return h.engine.Logs(ctx, m.ID, n)
}

func (h *Hub) Request(ctx context.Context, ref, op, path string, body io.Reader, out io.Writer) error {
	m, _, err := h.resolve(ctx, ref)
	if err != nil {
		return err
	}
	if m.State != "running" {
		return errors.New("请先启动机器")
	}
	if !m.Worker {
		return errors.New("该服务使用镜像原有的启动程序，不包含 DevHub Worker")
	}
	return h.engine.Request(ctx, m.ID, op, path, body, out)
}
