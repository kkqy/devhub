package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScheduleOneNodePerEnvironment(t *testing.T) {
	t.Setenv("DEVHUB_MAX_VMS", "2")
	local := &demoEngine{samples: map[string]Sample{}}
	h := testPool(t, local, ":memory:")
	other := &demoEngine{samples: map[string]Sample{}}
	h.nodes["spare"] = &node{Engine: other, status: NodeStatus{Name: "spare", nodeLimits: h.node(localNode).defaults, Disks: []ImageFile{{Name: "base.qcow2"}}}}
	h.order = append(h.order, "spare")
	h.node("local").status.Host = Host{Memory: 14 << 30, Total: 16 << 30}
	in := envForTest("同时联调")
	in.Machines = append(in.Machines, Spec{Role: "server", Image: "ubuntu", Kind: "container"})
	e, err := h.Acquire(in, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if len(local.nodes) != 0 || len(other.nodes) != 2 || e.Node != "spare" {
		t.Fatalf("不应跨主机分配：%v", e)
	}
	if err = h.Act(t.Context(), e.ID+"/client", "stop", "Web"); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if other.nodes[0].State != "exited" {
		t.Fatal("操作未到达原宿主机")
	}
	if _, err = h.Modify(e.ID, "release", "Web", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if len(other.nodes) != 0 {
		t.Fatal("回收遗漏远端资源")
	}
}

// 使用独立节点的真实 HTTP 处理器，Docker 接口由内存响应替代。
func TestNodeProtocol(t *testing.T) {
	d := &Docker{images: t.TempDir(), client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "/containers/json"):
			return response(`[{"Id":"external","Names":["/plain"],"State":"exited"},{"Id":"managed","State":"exited","Labels":{"devhub.environment":"env-x","devhub.role":"db","devhub.kind":"container"}}]`), nil
		case strings.HasSuffix(r.URL.Path, "/info"):
			return response(`{"Name":"remote","NCPU":4}`), nil
		case strings.HasSuffix(r.URL.Path, "/containers/managed/start"):
			return response(""), nil
		case strings.HasSuffix(r.URL.Path, "/networks/create"):
			return response(`{"Id":"n1"}`), nil
		default:
			t.Error("意外调用", r.URL)
			return nil, errors.New("请求错误")
		}
	})}}
	if err := os.WriteFile(filepath.Join(d.images, "remote.qcow2"), []byte("remote"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d.images, "remote.qcow2.state"), 0700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(NodeHandler(d, "node-token"))
	defer server.Close()
	bad := &remoteEngine{base: server.URL, token: "other"}
	if _, err := bad.List(t.Context()); err == nil {
		t.Fatal("接受了错误的节点令牌")
	}
	h := testPool(t, &demoEngine{samples: map[string]Sample{}}, ":memory:")
	raw, _ := json.Marshal([]map[string]string{{"name": "remote", "url": server.URL, "token": "node-token"}})
	if err := h.attach(string(raw)); err != nil {
		t.Fatal(err)
	}
	h.Sample(t.Context())
	peer := h.node("remote")
	if peer.status.Host.Name != "remote" {
		t.Fatalf("未收到指标 %v", peer.status)
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"vm_images","arguments":{"node":"remote"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	h.Handler().ServeHTTP(res, req)
	if b := res.Body.String(); !strings.Contains(b, "remote.qcow2") || !strings.Contains(b, `"firmware":"uefi"`) || !strings.Contains(b, `"size":6`) {
		t.Fatal("未能从指定节点读取基盘及元数据", b)
	}
	if err := peer.Action(t.Context(), "external", "start"); err == nil {
		t.Fatal("允许操作外部容器")
	}
	if err := peer.Action(t.Context(), "managed", "start"); err != nil {
		t.Fatal(err)
	}
	if id, err := peer.Network(t.Context(), "env-demo"); err != nil || id != "n1" {
		t.Fatal(id, err)
	}
}
