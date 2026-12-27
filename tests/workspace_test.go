//go:build integration

package tests

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// 可用带 VOLUME /workspace 的本地镜像同时验证匿名卷。所有文件只放在本次新申请的环境里。
func TestWorkspaceSnapshot(t *testing.T) {
	cli := os.Getenv("DEVHUB_TEST_CLI")
	if cli == "" {
		t.Skip("请指定 devhubctl 的绝对路径")
	}
	c, image := testClient(t)
	spec := map[string]any{"kind": "container", "image": image, "role": "server", "cpu": 1, "memory": 128,
		"env": map[string]string{"TEST_PROJECT": "示例"}, "init": `echo "$TEST_PROJECT" >> /workspace/init.txt`, "publish": []int{9000}}
	node := os.Getenv("DEVHUB_TEST_NODE")
	in := map[string]any{"node": node, "name": "工作区和快照验收", "machines": []any{spec}, "task_id": "workspace-" + rand.Text(), "lease_minutes": 30}
	var original, clone, snapshot struct{ ID, Node string }
	c.tool("env_acquire", in, &original)
	defer func() {
		for _, id := range []string{clone.ID, original.ID} {
			if id != "" {
				c.tool("env_release", map[string]string{"environment": id}, nil)
				c.wait(id, "", "released")
			}
		}
		if snapshot.ID != "" {
			c.tool("snapshot_delete", map[string]string{"snapshot": snapshot.ID}, nil)
		}
	}()
	var repeat struct{ ID, Node string }
	c.tool("env_acquire", in, &repeat)
	if node != "" && original.Node != node {
		t.Fatalf("原环境未在指定节点创建，期望 %s，实际 %s", node, original.Node)
	}
	if repeat != original {
		t.Fatal("找回同一任务时重复创建了环境")
	}
	ready := func(id string) {
		t.Helper()
		var result struct {
			Ready         bool
			Reason, Phase string
		}
		c.tool("env_wait", map[string]any{"environment": id, "timeout_seconds": 150}, &result)
		if !result.Ready {
			t.Fatalf("环境 %s 未就绪 %v", id, result)
		}
	}
	ready(original.ID)
	ref := original.ID + "/server"
	env := map[string]string{"environment": original.ID}
	var state struct {
		Machines map[string]struct{ Ports []string }
	}
	c.tool("env_status", env, &state)
	if len(state.Machines[ref].Ports) == 0 {
		t.Fatal("缺少发布的端口")
	}
	for _, pinned := range []bool{true, false} {
		var lease struct {
			Pinned  bool
			Expires string `json:"expires_at"`
		}
		c.tool("env_renew", map[string]any{"environment": original.ID, "pinned": pinned, "minutes": 30}, &lease)
		if lease.Pinned != pinned || pinned != (lease.Expires == "") {
			t.Fatal("固定或取消固定失败", lease)
		}
	}
	var batch struct {
		Results []struct {
			Output string
			Code   int `json:"exit_code"`
		}
	}
	c.tool("exec_batch", map[string]any{"commands": []map[string]string{{"machine": ref, "command": "cat /workspace/init.txt"}, {"machine": ref, "command": "exit 17"}, {"machine": ref, "command": "exit 8"}}}, &batch)
	if len(batch.Results) != 2 || batch.Results[0].Output != "示例\n" || batch.Results[1].Code != 17 {
		t.Fatal("初始化或批处理异常", batch)
	}
	dir := t.TempDir()
	project := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(project, "输入"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	binary := bytes.Repeat([]byte{0, 1, 9, 255, 6}, 1<<16)
	write("输入/数据.bin", binary)
	write("api.txt", []byte("初始版本"))
	write(".env", []byte("忽略本地配置"))
	call := func(op, src, dst string, extra ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), cli, append([]string{"-url", c.base, op, ref, src, dst}, extra...)...)
		cmd.Env = append(os.Environ(), "DEVHUB_TOKEN="+c.token)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v %s", op, err, out)
		}
		return out
	}
	const remote = "/workspace/project"
	const staging = "/workspace/临时/文件"
	c.tool("file_mkdir", map[string]string{"machine": ref, "path": staging}, nil)
	call("upload", filepath.Join(project, "api.txt"), staging+"/旧版")
	c.tool("file_move", map[string]string{"machine": ref, "path": staging + "/旧版", "destination": staging + "/新版"}, nil)
	var files struct{ Entries []struct{ Path string } }
	c.tool("file_list", map[string]string{"machine": ref, "path": staging}, &files)
	if len(files.Entries) != 1 || files.Entries[0].Path != "新版" {
		t.Fatal("重命名后文件列表异常", files)
	}
	for _, path := range []string{staging + "/新版", staging, "/workspace/临时"} {
		c.tool("file_delete", map[string]string{"machine": ref, "path": path}, nil)
	}
	call("sync", project, remote)
	var diff struct {
		Changed   []string
		Unchanged int
	}
	if err := json.Unmarshal(call("diff", project, remote), &diff); err != nil || diff.Unchanged != 2 || len(diff.Changed) != 0 {
		t.Fatal("增量差异异常", diff, err)
	}
	write("api.txt", []byte("第二版本"))
	var updated struct{ Written []string }
	if err := json.Unmarshal(call("sync", project, remote), &updated); err != nil || len(updated.Written) != 1 || updated.Written[0] != "api.txt" {
		t.Fatal("不应重复上传未变的文件", updated, err)
	}
	archive := filepath.Join(dir, "out.zip")
	call("collect", remote, archive)
	contents, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer contents.Close()
	f, err := contents.Open("输入/数据.bin")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || !bytes.Equal(data, binary) {
		t.Fatal("ZIP 二进制产物内容不匹配", err)
	}
	if _, err = contents.Open(".env"); err == nil {
		t.Fatal("误传 .env")
	}
	c.tool("env_stop", env, nil)
	c.wait(original.ID, "server", "exited")
	c.tool("snapshot_create", map[string]string{"environment": original.ID, "name": "验收基线"}, &snapshot)
	deadline := time.Now().Add(90 * time.Second)
	for {
		var result struct {
			Snapshots []struct{ ID, Stage, Problem string }
		}
		c.tool("snapshot_list", map[string]any{}, &result)
		done := false
		for _, s := range result.Snapshots {
			if s.ID != snapshot.ID {
				continue
			}
			if s.Stage == "failed" {
				t.Fatal("快照失败", s.Problem)
			}
			done = s.Stage == "ready"
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("保存快照超时")
		}
		time.Sleep(time.Second)
	}
	c.tool("env_acquire", map[string]string{"name": "独立副本", "snapshot": snapshot.ID}, &clone)
	if clone.Node != original.Node || snapshot.Node != original.Node {
		t.Fatalf("快照和副本没有保留原节点，原环境 %s，快照 %s，副本 %s", original.Node, snapshot.Node, clone.Node)
	}
	ready(clone.ID)
	ref = clone.ID + "/server"
	validate := func(label string) {
		t.Helper()
		file := filepath.Join(dir, label)
		call("download", remote+"/输入/数据.bin", file)
		if data, err := os.ReadFile(file); err != nil || !bytes.Equal(data, binary) {
			t.Fatal(label, "未恢复文件", err)
		}
		var init struct{ Text string }
		c.tool("file_read", map[string]string{"machine": ref, "path": "/workspace/init.txt"}, &init)
		if init.Text != "示例\n" {
			t.Fatalf("%s 重复执行了初始化脚本或丢失了数据 %q", label, init.Text)
		}
	}
	validate("副本")
	call("upload", filepath.Join(project, "api.txt"), remote+"/输入/数据.bin")
	c.tool("snapshot_restore", map[string]string{"snapshot": snapshot.ID}, nil)
	ready(original.ID)
	ref = original.ID + "/server"
	validate("恢复原环境")
}
