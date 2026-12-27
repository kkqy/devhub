//go:build integration

package tests

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
)

// 同一项目的两个 Agent 使用相同任务号。每套机器都应留在指定节点，并只能由所属账号操作。
func TestNodeAccess(t *testing.T) {
	remote := os.Getenv("DEVHUB_TEST_NODE")
	first, second := os.Getenv("DEVHUB_TEST_AGENT_A"), os.Getenv("DEVHUB_TEST_AGENT_B")
	if remote == "" || first == "" || second == "" {
		t.Skip("需要中心以外的节点和同一项目的两个 Agent 令牌")
	}
	center, image := testClient(t)
	task := "node-" + rand.Text()
	agents := []client{{t, center.base, first}, {t, center.base, second}}
	type allocation struct{ ID, Project, Owner, Node, Phase string }
	var envs [2]allocation
	for i, node := range []string{"local", remote} {
		agent := agents[i]
		request := map[string]any{"name": "节点和项目权限验收", "node": node, "task_id": task, "machines": []map[string]any{
			{"kind": "container", "role": "server", "image": image, "cpu": 1, "memory": 128, "env": map[string]string{"SLOT": node},
				"command": []string{"/bin/sh", "-c", `echo "$SLOT" >/workspace/task; exec socat TCP4-LISTEN:9000,reuseaddr,fork EXEC:'cat /workspace/task'`}},
			{"kind": "container", "role": "client", "image": image, "cpu": 1, "memory": 128, "ready": "server:9000"},
		}}
		var e allocation
		agent.tool("env_acquire", request, &e)
		if e.ID == "" || e.ID == envs[0].ID {
			t.Fatal("账号之间错误地复用了环境")
		}
		envs[i] = e
		defer func() {
			agent.tool("env_release", map[string]string{"environment": e.ID}, nil)
			agent.wait(e.ID, "", "released")
		}()
		if e.Node != node || e.Phase == "queued" {
			t.Fatalf("无法分配节点 %s，%s", node, e.Phase)
		}
	}
	if envs[0].Project == "" || envs[0].Project != envs[1].Project || envs[0].Owner == envs[1].Owner {
		t.Fatal("请使用同一项目的两个独立 Agent 账号")
	}
	for i, e := range envs {
		agent := agents[i]
		var ready struct {
			Ready  bool
			Reason string
		}
		agent.tool("env_wait", map[string]any{"environment": e.ID, "timeout_seconds": 120}, &ready)
		if !ready.Ready {
			t.Fatal(e.ID, ready.Reason)
		}
		var status struct {
			Machines map[string]struct{ Node string }
		}
		agent.tool("env_status", map[string]string{"environment": e.ID}, &status)
		if status.Machines[e.ID+"/server"].Node != e.Node || status.Machines[e.ID+"/client"].Node != e.Node {
			t.Fatal("同一任务的机器分配到了不同节点")
		}
		var out struct{ Output string }
		agent.tool("exec", map[string]string{"machine": e.ID + "/client", "command": "socat -T 3 -u TCP4:server:9000 STDOUT"}, &out)
		if out.Output != e.Node+"\n" {
			t.Fatal("测试服务未返回该环境的节点名称")
		}
		expectCode := func(tool string, args map[string]any, code string) {
			t.Helper()
			request, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
			var reply struct {
				Result struct {
					IsError           bool
					StructuredContent struct{ Code string }
				}
			}
			raw := agent.request("POST", "/mcp", bytes.NewReader(request))
			if err := json.Unmarshal(raw, &reply); err != nil || !reply.Result.IsError || reply.Result.StructuredContent.Code != code {
				t.Fatalf("节点 %s 调用 %s 应返回 %s，收到 %s", e.Node, tool, code, raw)
			}
		}
		expectCode("env_status", map[string]any{"environment": envs[1-i].ID}, "forbidden")
		expectCode("log_wait", map[string]any{"machine": e.ID + "/client", "path": "/workspace/等待超时.log", "contains": "还未到达", "timeout_seconds": 1}, "timeout")
	}
}
