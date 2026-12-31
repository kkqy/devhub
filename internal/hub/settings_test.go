package hub

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func settingsCall(t *testing.T, api http.Handler, key, method, path, body string, status int) string {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res := httptest.NewRecorder()
	api.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("%s %s 返回 %d，预期 %d，%s", method, path, res.Code, status, res.Body)
	}
	return res.Body.String()
}

func settingsRequest(t *testing.T, api http.Handler, node, body string, status int) []byte {
	t.Helper()
	method := http.MethodPatch
	if body == "" {
		method = http.MethodGet
	}
	return []byte(settingsCall(t, api, "", method, "/api/nodes/"+node+"/settings", body, status))
}

func TestSettingsPersistenceAndReset(t *testing.T) {
	t.Setenv("DEVHUB_RESERVE_MIB", "4096")
	t.Setenv("DEVHUB_MAX_VMS", "3")
	t.Setenv("DEVHUB_LEASE_MINUTES", "90")
	t.Setenv("DEVHUB_PRESSURE_PERCENT", "1.25")
	t.Setenv("DEVHUB_NODES", `[{"name":"lab","url":"http://127.0.0.1","token":"node-token","reserve_mib":8192,"pressure_percent":0.5}]`)
	dir := t.TempDir()
	engine := NewDocker(filepath.Join(dir, "docker.sock"), dir, "vm", "worker")
	db := filepath.Join(dir, "hub.db")
	h := testPool(t, engine, db)
	api := h.Handler()
	settingsRequest(t, api, "local", `{"reserve_mib":0,"pressure_percent":0.75,"default_lease_minutes":0}`, 200)
	settingsRequest(t, api, "lab", `{"max_vms":0}`, 200)
	for _, patch := range []string{
		`{"max_vms":3,"pressure_percent":0}`, `{"max_vms":-1}`, `{"reserve_mib":1.5}`,
		`{"pressure_percent":100.1}`, `{"default_lease_minutes":525601}`, `{"unknown":1}`,
		`null`, `{"max_vms":2} {}`,
	} {
		settingsRequest(t, api, "lab", patch, 400)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// 修改部署默认值后，只应影响未覆盖的项。
	t.Setenv("DEVHUB_RESERVE_MIB", "2048")
	t.Setenv("DEVHUB_MAX_VMS", "5")
	t.Setenv("DEVHUB_LEASE_MINUTES", "60")
	h = testPool(t, engine, db)
	api = h.Handler()
	if h.lease != 0 || h.node(localNode).status.nodeLimits != (nodeLimits{0, 5, 0.75}) || h.node("lab").status.nodeLimits != (nodeLimits{8192, 0, 0.5}) {
		t.Fatal("重启后各节点的调度参数或全局租期错误")
	}
	raw := settingsRequest(t, api, "lab", "", 200)
	var view struct {
		Defaults struct {
			nodeLimits
			Lease int `json:"default_lease_minutes"`
		}
		Overrides map[string]float64
	}
	if err := json.Unmarshal(raw, &view); err != nil || view.Defaults.nodeLimits != (nodeLimits{8192, 5, 0.5}) ||
		view.Defaults.Lease != 60 || !maps.Equal(view.Overrides, map[string]float64{"max_vms": 0, "default_lease_minutes": 0}) {
		t.Fatalf("调度表单没有正确区分默认值和单独设置的值 %s", raw)
	}
	settingsRequest(t, api, "lab", `{"max_vms":null,"default_lease_minutes":null}`, 200)
	settingsRequest(t, api, "local", `{"reserve_mib":null}`, 200)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = testPool(t, engine, db)
	if h.lease != 60 || h.node(localNode).status.nodeLimits != (nodeLimits{2048, 5, 0.75}) || h.node("lab").status.nodeLimits != (nodeLimits{8192, 5, 0.5}) {
		t.Fatal("单项恢复默认值后，其他设置被覆盖或恢复结果未持久化")
	}
}

func TestSettingsQueueAndLease(t *testing.T) {
	t.Setenv("DEVHUB_RESERVE_MIB", "4096")
	t.Setenv("DEVHUB_MAX_VMS", "2")
	t.Setenv("DEVHUB_LEASE_MINUTES", "90")
	t.Setenv("DEVHUB_PRESSURE_PERCENT", "1")
	d := &demoEngine{samples: map[string]Sample{}}
	h := testPool(t, d, ":memory:")
	h.node(localNode).status.Host = Host{Total: 16 << 30, Memory: 8 << 30, Pressure: 0.5}
	api := h.Handler()
	e, err := h.Acquire(envForTest("联调"), "MCP")
	if err != nil || e.Phase != "queued" || !strings.Contains(e.QueueReason, "4096 MiB") {
		t.Fatal(e, err)
	}
	apply := func(body string) Environment {
		t.Helper()
		settingsRequest(t, api, localNode, body, 200)
		select {
		case <-h.reschedule:
			h.maintain(t.Context())
			h.jobs.Wait()
		default:
			t.Fatal("更新设置后没有通知调度器")
		}
		current, err := h.get(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	pending := apply(`{"reserve_mib":1024,"pressure_percent":0.5,"default_lease_minutes":25}`)
	state, err := h.State(t.Context())
	if err != nil || pending.Phase != "queued" || !strings.Contains(pending.QueueReason, "内存压力") ||
		len(state.Alerts) == 0 || !strings.Contains(state.Alerts[0], "内存压力") || state.Nodes[0].Available != 7168 || state.DefaultLease != 25 {
		t.Fatal("内存压力等于阈值时应暂停新增分配并提示", pending, state.Alerts, err)
	}
	running := apply(`{"pressure_percent":null}`)
	if running.Phase != "active" || running.LeaseMinutes != 90 || running.ExpiresAt.Sub(running.LastActive) != 90*time.Minute {
		t.Fatal("恢复默认阈值后应按原租期分配", running)
	}
	after := apply(`{"max_vms":0}`)
	next, err := h.Acquire(envForTest("后续联调"), "MCP")
	if err != nil || next.Phase != "queued" || next.LeaseMinutes != 25 || !strings.Contains(next.QueueReason, "虚拟机") ||
		!after.ExpiresAt.Equal(running.ExpiresAt) || len(d.nodes) != 1 || d.nodes[0].State != "running" {
		t.Fatal("降低配额只能影响新分配，不能中断原任务或改变其租约", after, next, err)
	}
}

func TestNodeConnectionsAndRemoval(t *testing.T) {
	t.Setenv("DEVHUB_NODES", `[{"name":"old","url":"http://127.0.0.1:8800","token":"old-token"}]`)
	dir := t.TempDir()
	engine := NewDocker(filepath.Join(dir, "docker.sock"), dir, "vm", "worker")
	db := filepath.Join(dir, "hub.db")
	h := testPool(t, engine, db)
	api := h.Handler()
	const path = "/api/settings/nodes"
	const lab = path + "/lab"
	settingsCall(t, api, "", "POST", path, `{"name":"lab","url":"http://127.0.0.1:8801/","token":"node-token"}`, 200)
	settingsRequest(t, api, "lab", `{"accel":"tcg","reserve_mib":6000}`, 200)
	settingsRequest(t, api, "lab", `{"accel":"other"}`, 400)
	settingsCall(t, api, "", "PATCH", lab, `{"url":"http://127.0.0.1:8802","token":""}`, 200)
	list := settingsCall(t, api, "", "GET", path, "", 200)
	if strings.Contains(list, "token") || !strings.Contains(list, ":8802") {
		t.Fatalf("节点连接信息错误 %s", list)
	}
	settingsCall(t, api, "", "DELETE", path+"/old", "", 200)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = testPool(t, engine, db)
	api = h.Handler()
	n := h.node("lab")
	if h.node("old") != nil || n == nil || n.config.Token != "node-token" || n.config.URL != "http://127.0.0.1:8802" || n.status.Accel != "tcg" || n.status.Reserve != 6000 {
		t.Fatal("重启后没有保留节点地址、令牌、调度设置或移除状态")
	}
	for _, e := range []Environment{
		{ID: "env-test", Node: "lab", Phase: "active"},
		{ID: "env-test", RequestedNode: "lab", Phase: "queued"},
	} {
		if err := h.save(e); err != nil {
			t.Fatal(err)
		}
		settingsCall(t, api, "", "DELETE", lab, "", 400)
	}
	if err := h.save(Environment{ID: "env-test", RequestedNode: "lab", Phase: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if err := h.saveSnapshot(Snapshot{ID: "copy", Node: "lab", Stage: "ready"}); err != nil {
		t.Fatal(err)
	}
	settingsCall(t, api, "", "DELETE", lab, "", 400)
	if _, err := h.db.Exec("DELETE FROM snapshots WHERE id='copy'"); err != nil {
		t.Fatal(err)
	}
	settingsCall(t, api, "", "DELETE", lab, "", 200)
	if h.node("lab") != nil || len(h.nodeList()) != 1 {
		t.Fatal("移除空闲节点后仍参与调度")
	}
}
