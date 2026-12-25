package hub

import (
	"path/filepath"
	"slices"
	"testing"
)

// 模拟同一台主机上存在复制了标签的容器，环境重置、按角色操作都必须以记录的 ID 为准。
func TestOwnershipAcrossRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "devhub.db")
	d := &demoEngine{samples: map[string]Sample{}}
	h, err := Open(path, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	e, err := h.Acquire(Create{Name: "任务", Machines: []Spec{{Role: "server", Kind: "container", Image: "ubuntu"}}}, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	original := d.nodes[0].ID
	copyNode := d.nodes[0]
	copyNode.ID = "external"
	d.nodes = slices.Insert(d.nodes, 0, copyNode)

	h, err = Open(path, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	state, err := h.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Machines) != 2 || state.Machines[0].Managed || !state.Machines[1].Managed {
		t.Fatal("只应接管创建时登记的容器")
	}
	if err := h.Act(ctx, copyNode.ID, "stop", "Web"); err == nil {
		t.Fatal("外部容器被接管")
	}
	if err := h.Act(ctx, e.ID+"/server", "pause", "MCP"); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if d.nodes[0].State != "running" || d.nodes[1].State != "paused" {
		t.Fatal("暂停目标错误")
	}
	if _, err := h.Modify(e.ID, "reset", "Web", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if len(d.nodes) != 2 || d.nodes[0].ID != copyNode.ID || d.nodes[1].ID == original {
		t.Fatal("重置范围错误")
	}
	if _, err := h.Modify(e.ID, "release", "MCP", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if len(d.nodes) != 1 || d.nodes[0].ID != copyNode.ID {
		t.Fatal("释放时影响了外部容器")
	}
}
