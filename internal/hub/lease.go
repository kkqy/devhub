package hub

import (
	"context"
	"errors"
	"slices"
	"time"
)

type Lease struct {
	Environment string `json:"environment"`
	Minutes     int    `json:"minutes,omitzero"`
	Pinned      *bool  `json:"pinned,omitempty"`
}

func (h *Hub) renew(ctx context.Context, in Lease) (Environment, error) {
	h.change.Lock()
	defer h.change.Unlock()
	e, err := h.permitted(ctx, in.Environment, true)
	if err != nil {
		return e, err
	}
	if !slices.Contains([]string{"active", "queued", "expired", "failed"}, e.Phase) {
		return e, errors.New("请等待当前操作结束再续租")
	}
	if in.Minutes < 0 || in.Minutes > 525600 {
		return e, errors.New("租约时长需要在 1 分钟到一年之间")
	}
	if in.Minutes > 0 {
		e.LeaseMinutes = in.Minutes
	}
	if e.LeaseMinutes == 0 {
		e.LeaseMinutes = h.lease
	}
	if in.Pinned != nil {
		e.Pinned = *in.Pinned
	}
	if e.Phase != "queued" {
		e.setExpiry(time.Now())
		if e.Phase == "expired" {
			e.Phase = "active"
		}
	}
	if err = h.save(e); err == nil {
		h.record(Event{At: time.Now(), Name: e.Name, Environment: e.ID, Source: actor(ctx).Name, Action: "更新租约"})
	}
	return e, err
}

func (h *Hub) maintain(ctx context.Context) {
	envs, err := readRows[Environment](h.db, `SELECT body FROM environments WHERE json_extract(body,'$.phase') IN ('active','failed','queued') ORDER BY json_extract(body,'$.created')`)
	if err != nil {
		return
	}
	for _, old := range envs {
		if ctx.Err() != nil {
			return
		}
		if old.Phase != "queued" && (old.Pinned || old.ExpiresAt.IsZero() || time.Now().Before(old.ExpiresAt)) {
			continue
		}
		h.checkLease(ctx, old.ID)
	}
	if h.images != nil {
		h.images.schedule(ctx)
	}
	h.checkSessions()
}

func (h *Hub) checkLease(ctx context.Context, id string) {
	h.change.Lock()
	defer h.change.Unlock()
	e, err := h.get(id)
	if err != nil {
		return
	}
	if e.Phase == "queued" {
		before := e
		if err = h.place(ctx, &e); err != nil {
			e.Phase, e.Problem, e.QueueReason = "failed", err.Error(), ""
			_ = h.save(e)
		} else if e.Phase != "queued" || e.QueueReason != before.QueueReason || e.Node != before.Node {
			_ = h.begin(&e)
		}
		return
	}
	if e.Pinned || e.ExpiresAt.IsZero() || time.Now().Before(e.ExpiresAt) || (e.Phase != "active" && e.Phase != "failed") || h.node(e.Node) == nil {
		return
	}
	if e.Phase == "failed" && e.Network == "" {
		return
	}
	e.Phase = "changing"
	if h.save(e) != nil {
		return
	}
	h.run(e, "系统", "租约到期，停止机器", func(ctx context.Context, e *Environment) error {
		if err := h.switchAll(ctx, *e, "stop"); err != nil {
			return err
		}
		e.Phase = "expired"
		return nil
	})
}

func (l *imageLibrary) schedule(ctx context.Context) {
	h := l.h
	waiting, err := readRows[ImageJob](h.db, `SELECT body FROM image_jobs WHERE json_extract(body,'$.stage')='waiting' ORDER BY json_extract(body,'$.created')`)
	if err != nil {
		return
	}
	for _, old := range waiting {
		h.change.Lock()
		j, err := l.get(old.ID)
		l.mu.Lock()
		busy := l.active[old.ID] != nil
		l.mu.Unlock()
		if err == nil && !busy && j.Stage == "waiting" {
			if err := l.admit(ctx, &j); err != nil {
				j.Problem = err.Error()
				_ = l.persist(&j, "failed")
			} else if j.Stage == "preparing" {
				if l.persist(&j, "preparing") == nil {
					l.launchJob(j)
				}
			} else if j.Problem != old.Problem {
				_ = l.persist(&j, "waiting")
			}
		}
		h.change.Unlock()
	}
}

func (l *imageLibrary) admit(ctx context.Context, j *ImageJob) error {
	rows, err := l.h.inventory(ctx, localNode)
	if err != nil {
		return err
	}
	if rows[0].vmIssue != "" {
		return errors.New(rows[0].vmIssue)
	}
	j.Problem = rows[0].shortage(demand{memory: j.Memory + 512, vms: 1})
	j.Stage = "preparing"
	if j.Problem != "" {
		j.Stage = "waiting"
	}
	return nil
}
