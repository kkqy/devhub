//go:build integration

package tests

import (
	"bytes"
	"cmp"
	"image/png"
	"os"
	"strings"
	"testing"
)

// 桌面测试只在显式指定 Windows 基盘时运行。截图只在内存中检查，不保存桌面内容。
func TestWindowsDesktop(t *testing.T) {
	disk := os.Getenv("DEVHUB_TEST_WINDOWS")
	if disk == "" {
		t.Skip("未指定带交互桌面的 Windows 基盘")
	}
	c, image := testClient(t)
	var acquired struct{ ID string }
	c.tool("env_acquire", map[string]any{
		"name": "Windows 联调验收",
		"machines": []map[string]any{
			{"role": "server", "kind": "container", "image": image, "cpu": 1, "memory": 128},
			{"role": "client", "kind": "vm", "image": disk, "os": "windows", "cpu": 4, "memory": 8192, "firmware": cmp.Or(os.Getenv("DEVHUB_TEST_FIRMWARE"), "uefi")},
		},
	}, &acquired)
	id := acquired.ID
	env := map[string]string{"environment": id}
	defer func() {
		c.tool("env_release", env, nil)
		c.wait(id, "", "released")
	}()
	node := c.wait(id, "client", "running")
	c.wait(id, "server", "running")
	var state struct {
		Machines map[string]struct{ IP string }
	}
	c.tool("env_status", env, &state)
	ip := state.Machines[id+"/server"].IP
	if ip == "" {
		t.Fatal("未获得 Linux 服务地址")
	}
	c.tool("process_start", map[string]string{"machine": id + "/server", "command": "exec socat TCP4-LISTEN:9000,reuseaddr,fork EXEC:'echo " + id + "'"}, nil)
	var result struct {
		Output string
		Exit   int `json:"exit_code"`
	}
	cmd := `$c = [Net.Sockets.TcpClient]::new('` + ip + `',9000)
$r = [IO.StreamReader]::new($c.GetStream())
$r.ReadLine()
$c.Close()`
	c.tool("exec", map[string]any{"machine": id + "/client", "command": cmd, "timeout_seconds": 180}, &result)
	if result.Exit != 0 || strings.TrimSpace(result.Output) != id {
		t.Fatalf("Windows 客户端读取 Linux 服务失败，%s", result.Output)
	}
	shot := c.request("GET", "/api/machines/"+node+"/screenshot", nil)
	size, err := png.DecodeConfig(bytes.NewReader(shot))
	if err != nil {
		t.Fatal("截图不是有效 PNG", err)
	}
	t.Logf("已连通 Linux 服务，Windows 主屏截图 %d × %d", size.Width, size.Height)
}
