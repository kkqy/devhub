//go:build integration

// 通过真实 HTTP 入口验证两个任务能否使用同名角色、相同端口和相同文件路径。
package tests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type client struct {
	t           *testing.T
	base, token string
}

func (c client) request(method, path string, body io.Reader) []byte {
	if path != "/api/state" && path != "/mcp" {
		c.t.Log(method, path)
	}
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != 200 {
		c.t.Fatalf("请求 %s 失败，%v %s %s", path, err, r.Status, data)
	}
	return data
}

func (c client) tool(name string, in any, out any) {
	c.t.Log("MCP", name)
	c.t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": in}})
	if err != nil {
		c.t.Fatal(err)
	}
	var call struct {
		Result struct {
			IsError           bool
			StructuredContent json.RawMessage
		}
		Error json.RawMessage
	}
	raw := c.request("POST", "/mcp", bytes.NewReader(payload))
	if err := json.Unmarshal(raw, &call); err != nil || call.Result.IsError || len(call.Error) > 0 {
		c.t.Fatalf("调用 %s 失败，%s", name, raw)
	}
	if out != nil {
		if err := json.Unmarshal(call.Result.StructuredContent, out); err != nil {
			c.t.Fatalf("解析 %s 结果失败，%v，%s", name, err, raw)
		}
	}
}

func (c client) wait(id, role, state string) string {
	c.t.Helper()
	start := time.Now()
	deadline := start.Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		var s struct {
			Error        string
			Images       struct{ Accel string }
			Environments []struct{ ID, Name, Phase, Problem string }
			Machines     []struct {
				ID, Role, Environment, Kind, OS, State, Health string
				Managed                                        bool
			}
		}
		raw := c.request("GET", "/api/state", nil)
		if err := json.Unmarshal(raw, &s); err != nil || s.Error != "" {
			c.t.Fatalf("读取引擎失败，%v %s", err, s.Error)
		}
		found, active := false, false
		for _, e := range s.Environments {
			if e.ID != id {
				continue
			}
			found = true
			if e.Phase == "failed" {
				c.t.Fatalf("%s 失败，%s", id, e.Problem)
			}
			active = e.Phase == "active"
		}
		if state == "released" && !found {
			return ""
		}
		for _, m := range s.Machines {
			if !active || !m.Managed || m.Environment != id || m.Role != role {
				continue
			}
			if state == "running" && m.Kind == "vm" {
				if s.Images.Accel == "tcg" {
					deadline = start.Add(20 * time.Minute)
				} else if m.OS == "windows" {
					deadline = start.Add(6 * time.Minute)
				}
			}
			if m.State == state && (state != "running" || m.Health == "healthy") {
				return m.ID
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	c.t.Fatal("等待超时", id, role, state)
	return ""
}

func testClient(t *testing.T) (client, string) {
	t.Helper()
	base, image := os.Getenv("DEVHUB_TEST_URL"), os.Getenv("DEVHUB_TEST_IMAGE")
	if base == "" || image == "" {
		t.Skip("请指定测试实例与包含 /bin/sh、cat 和 socat 的 Linux 镜像")
	}
	c := client{t, strings.TrimSuffix(base, "/"), os.Getenv("DEVHUB_TEST_TOKEN")}
	var hello struct {
		Result struct {
			ServerInfo struct{ Name string }
		}
	}
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"devhub-test","version":"1"},"capabilities":{}}}`)
	data := c.request("POST", "/mcp", body)
	if err := json.Unmarshal(data, &hello); err != nil || hello.Result.ServerInfo.Name != "devhub" {
		t.Fatalf("MCP 初始化失败，%s", data)
	}
	return c, image
}

func TestAgentIsolation(t *testing.T) {
	c, image := testClient(t)
	ids := []string{}
	defer func() {
		for _, id := range ids {
			if id != "" {
				c.tool("env_release", map[string]string{"environment": id}, nil)
				c.wait(id, "", "released")
			}
		}
	}()
	spec := func(role string) map[string]any {
		return map[string]any{"role": role, "kind": "container", "image": image, "cpu": 1, "memory": 128}
	}
	for _, name := range []string{"任务 A", "任务 B"} {
		var result struct{ ID string }
		c.tool("env_acquire", map[string]any{"name": name, "machines": []map[string]any{spec("server"), spec("client")}}, &result)
		ids = append(ids, result.ID)
		t.Log("申请", name, result.ID)
	}
	if ids[0] == ids[1] {
		t.Fatal("两次分配得到同一个环境")
	}
	var serverID string
	jobs := map[string]string{}
	for _, id := range ids {
		node := c.wait(id, "server", "running")
		serverID = node
		c.wait(id, "client", "running")
		t.Log("已就绪", id, node)
		c.request("PUT", "/api/machines/"+node+"/file?path=/workspace/value", strings.NewReader(id))
		data := c.request("GET", "/api/machines/"+node+"/file?path=/workspace/value", nil)
		if string(data) != id {
			t.Fatal("文件传输内容不匹配")
		}
		var job struct{ ID string }
		c.tool("process_start", map[string]string{"machine": id + "/server", "command": "echo " + id + "; exec socat TCP4-LISTEN:9000,reuseaddr,fork EXEC:'cat /workspace/value'"}, &job)
		if job.ID == "" {
			t.Fatal("进程没有返回 ID")
		}
		jobs[id] = job.ID
		c.tool("network_check", map[string]string{"machine": id + "/client", "address": "server:9000"}, nil)
	}
	check := func(id string) {
		t.Helper()
		var out struct {
			Output string
			Exit   int `json:"exit_code"`
		}
		c.tool("exec", map[string]string{"machine": id + "/client", "command": "socat -T 3 -u TCP4:server:9000 STDOUT"}, &out)
		if out.Output != id || out.Exit != 0 {
			t.Fatalf("读到了不属于 %s 的内容 %q，退出码 %d", id, out.Output, out.Exit)
		}
	}
	check(ids[0])
	check(ids[1])
	t.Log("两个 client 从同名地址 server:9000 读到了各自的任务 ID")
	c.request("POST", "/api/environments/"+ids[0]+"/release", nil)
	c.wait(ids[0], "", "released")
	ids[0] = ""
	id := ids[1]
	check(id)
	t.Log("已释放 A，B 仍可执行")
	c.request("POST", "/api/machines/"+serverID+"/pause", nil)
	c.wait(id, "server", "paused")
	c.tool("machine_action", map[string]string{"machine": id + "/server", "action": "unpause"}, nil)
	c.wait(id, "server", "running")
	check(id)
	var read struct{ Text string }
	process := map[string]string{"machine": id + "/server", "id": jobs[id]}
	c.tool("process_read", process, &read)
	if !strings.HasPrefix(read.Text, id) {
		t.Fatal("后台输出异常", read.Text)
	}
	c.tool("process_stop", process, nil)
	c.tool("env_reset", map[string]string{"environment": id}, nil)
	if c.wait(id, "server", "running") == serverID {
		t.Fatal("重置后仍是原容器")
	}
	var result struct {
		Exit int `json:"exit_code"`
	}
	c.tool("exec", map[string]string{"machine": id + "/server", "command": "test ! -e /workspace/value"}, &result)
	if result.Exit != 0 {
		t.Fatal("重置未清空数据")
	}
	t.Log("暂停恢复后仍能联通，重置后旧数据已清除")
}
