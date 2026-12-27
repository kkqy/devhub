package hub

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func testPool(t *testing.T, d Engine, path string) *Hub {
	t.Helper()
	h, err := Open(path, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}
func envForTest(name string) Create {
	return Create{Name: name, TaskID: name, Machines: []Spec{{Kind: "vm", Role: "client", Image: "base.qcow2", Memory: 4096}}}
}
func TestQueueLeaseAndRestart(t *testing.T) {
	t.Setenv("DEVHUB_MAX_VMS", "1")
	d := &demoEngine{samples: map[string]Sample{}}
	path := filepath.Join(t.TempDir(), "hub.db")
	h := testPool(t, d, path)
	in := envForTest("同一任务")
	var g sync.WaitGroup
	ids := make([]string, 4)
	for i := range ids {
		g.Go(func() {
			e, err := h.Acquire(in, "MCP")
			if err != nil {
				t.Error(err)
			}
			ids[i] = e.ID
		})
	}
	g.Wait()
	h.jobs.Wait()
	if len(slices.Compact(ids)) != 1 || len(d.nodes) != 1 {
		t.Fatalf("重复分配了环境 %v", ids)
	}
	second, err := h.Acquire(envForTest("另一个任务"), "MCP")
	if err != nil || second.Phase != "queued" || second.QueueReason == "" || !second.ExpiresAt.IsZero() {
		t.Fatalf("应排队并保留完整租期 %+v %v", second, err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h = testPool(t, d, path)
	first, _ := h.get(ids[0])
	first.ExpiresAt = time.Now().Add(-time.Minute)
	first.Pinned = true
	if err = h.save(first); err != nil {
		t.Fatal(err)
	}
	h.maintain(t.Context())
	h.jobs.Wait()
	if len(d.nodes) != 1 || d.nodes[0].State != "running" {
		t.Fatal("固定的环境不得自动停机")
	}
	first.Pinned = false
	if err = h.save(first); err != nil {
		t.Fatal(err)
	}
	h.maintain(t.Context())
	h.jobs.Wait()
	h.maintain(t.Context())
	h.jobs.Wait()
	first, _ = h.get(first.ID)
	second, _ = h.get(second.ID)
	if first.Phase != "expired" || first.Machines[0].ID == "" || d.nodes[0].State != "exited" || second.Phase != "active" || len(d.nodes) != 2 {
		t.Fatalf("租约或恢复异常 %+v %+v", first, second)
	}
	if err = h.Act(t.Context(), first.ID+"/client", "start", "Web"); err == nil {
		t.Fatal("重启绕过配额")
	}
	if _, err = h.Modify(second.ID, "release", "Web", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if _, err = h.Modify(first.ID, "start", "MCP", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if len(d.nodes) != 1 || d.nodes[0].ID != first.Machines[0].ID || d.nodes[0].State != "running" {
		t.Fatal("续用时没有保留原实例")
	}
}

type failEngine struct {
	*demoEngine
	blocked chan struct{}
}

func (f *failEngine) Create(ctx context.Context, env string, s Spec) (string, error) {
	if s.Role == "second" {
		if f.blocked != nil {
			close(f.blocked)
			<-ctx.Done()
		}
		return "", errors.New("引擎启动失败")
	}
	return f.demoEngine.Create(ctx, env, s)
}
func TestFailedAndCancelledCreation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		d := &failEngine{demoEngine: &demoEngine{samples: map[string]Sample{}}}
		if cancel {
			d.blocked = make(chan struct{})
		}
		h := testPool(t, d, ":memory:")
		in := envForTest("连续申请")
		in.Machines = append(in.Machines, Spec{Kind: "container", Role: "second", Image: "test"})
		e, err := h.Acquire(in, "MCP")
		if err != nil {
			t.Fatal(err)
		}
		want := "failed"
		if cancel {
			<-d.blocked
			if _, err = h.Modify(e.ID, "cancel", "MCP", nil); err != nil {
				t.Fatal(err)
			}
			want = "cancelled"
		}
		h.jobs.Wait()
		e, _ = h.get(e.ID)
		if e.Phase != want || e.Network != "" || len(d.nodes) != 0 || e.Machines[0].ID != "" {
			t.Fatalf("未正确清理 %+v", e)
		}
		if _, err = h.Modify(e.ID, "start", "MCP", nil); err == nil {
			t.Fatal("不能把已清空的环境标记为已启动")
		}
	}
}

func TestAdmissionIncludesResidentMemoryAndBuilder(t *testing.T) {
	t.Setenv("DEVHUB_MAX_VMS", "3")
	t.Setenv("DEVHUB_RESERVE_MIB", "2048")
	d := &demoEngine{samples: map[string]Sample{}}
	h := testPool(t, d, ":memory:")
	n := h.node("local")
	n.status.Host = Host{Total: 16000 << 20, Memory: 8000 << 20}
	e, err := h.Acquire(envForTest("联调"), "MCP")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	e, _ = h.get(e.ID)
	n.samples = map[string]Sample{e.Machines[0].ID: {Memory: 2048 << 20}}
	rows := h.inspect(t.Context(), []Environment{e}, []ImageJob{{Stage: "preparing", BuildRequest: BuildRequest{Memory: 4096}}})
	if rows[0].Available != 0 || rows[0].VMs != 2 {
		t.Fatalf("漏算安装机 %+v", rows[0].NodeStatus)
	}
	rows = h.inspect(t.Context(), []Environment{e}, nil)
	if rows[0].Available != 3392 {
		t.Fatal("可分配内存计算错误", rows[0].Available)
	}
	n.status.Host.Pressure = 2
	in := Create{Name: "编译", Machines: []Spec{{Kind: "container", Role: "dev", Image: "ubuntu"}}}
	q, err := h.Acquire(in, "MCP")
	if err != nil || q.Phase != "queued" {
		t.Fatalf("系统正在换页，仍然分配了新机器 %+v", q)
	}
	if _, err = h.Modify(q.ID, "cancel", "MCP", nil); err != nil {
		t.Fatal(err)
	}
	n.status.Host.Pressure = 0
	h.maintain(t.Context())
	h.jobs.Wait()
	if len(d.nodes) != 1 {
		t.Fatal("已取消的请求仍在排队")
	}
}
