//go:build integration

package tests

import (
	"bytes"
	"cmp"
	"image/png"
	"os"
	"strconv"
	"strings"
	"testing"
)

// 仅在明确指定测试基盘后开机。双套验收另行启用，避免在小机器上同时启动两台 Windows。
func TestWindowsDesktop(t *testing.T) {
	runDesktops(t, 1)
}

func TestTwoWindowsEnvironments(t *testing.T) {
	if os.Getenv("DEVHUB_TEST_PAIR") != "1" {
		t.Skip("双桌面联调需要 DEVHUB_TEST_PAIR=1")
	}
	runDesktops(t, 2)
}

func runDesktops(t *testing.T, count int) {
	disk := os.Getenv("DEVHUB_TEST_WINDOWS")
	if disk == "" {
		t.Skip("未指定带交互桌面的 Windows 基盘")
	}
	memory, err := strconv.Atoi(cmp.Or(os.Getenv("DEVHUB_TEST_WINDOWS_MEMORY"), "8192"))
	if err != nil || memory <= 0 {
		t.Fatal("请填写有效的 Windows 内存（MiB）")
	}
	c, image := testClient(t)
	ids := make([]string, 0, count)
	for i := 0; i < count; i++ {
		var acquired struct {
			ID, Phase string
			Reason    string `json:"queue_reason"`
		}
		c.tool("env_acquire", map[string]any{
			"name": "Windows 联调验收 " + strconv.Itoa(i+1),
			"machines": []map[string]any{
				{"role": "server", "kind": "container", "image": image, "cpu": 1, "memory": 128},
				{"role": "client", "kind": "vm", "image": disk, "os": "windows", "cpu": 4, "memory": memory, "firmware": cmp.Or(os.Getenv("DEVHUB_TEST_FIRMWARE"), "uefi")},
			},
		}, &acquired)
		id := acquired.ID
		defer func() {
			c.tool("env_release", map[string]string{"environment": id}, nil)
			c.wait(id, "", "released")
		}()
		if acquired.Phase == "queued" {
			t.Fatalf("没有足够的并行测试资源，%s", acquired.Reason)
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		c.wait(id, "server", "running")
		c.tool("process_start", map[string]string{"machine": id + "/server", "command": "echo " + id + " > /workspace/token; exec socat TCP4-LISTEN:9000,reuseaddr,fork EXEC:'cat /workspace/token'"}, nil)
	}
	// 等两套客户端都读完各自的服务再读回剪贴板，避免只验证到先后执行的同一桌面。
	for _, id := range ids {
		node := c.wait(id, "client", "running")
		env := map[string]string{"environment": id}
		var state struct {
			Machines map[string]struct{ IP string }
		}
		c.tool("env_status", env, &state)
		ip := state.Machines[id+"/server"].IP
		if ip == "" {
			t.Fatal("未获得 Linux 服务地址")
		}
		client := id + "/client"
		var result struct {
			Output string
			Exit   int `json:"exit_code"`
		}
		command := `$c = [Net.Sockets.TcpClient]::new('` + ip + `',9000)
$r = [IO.StreamReader]::new($c.GetStream())
$r.ReadLine()
$c.Close()`
		c.tool("exec", map[string]any{"machine": client, "command": command, "timeout_seconds": 180}, &result)
		if result.Exit != 0 || strings.TrimSpace(result.Output) != id {
			t.Fatalf("Windows 客户端读取 Linux 服务失败，%s", result.Output)
		}
		shot := c.request("GET", "/api/machines/"+node+"/screenshot", nil)
		size, err := png.DecodeConfig(bytes.NewReader(shot))
		if err != nil {
			t.Fatal("截图不是有效 PNG", err)
		}
		t.Logf("%s 已连通 Linux 服务，Windows 主屏截图 %d × %d", id, size.Width, size.Height)
		if count == 2 || os.Getenv("DEVHUB_TEST_AUTOMATION") == "1" {
			c.tool("clipboard", map[string]any{"machine": client, "action": "set", "text": "联调 " + id, "timeout_seconds": 120}, nil)
		}
	}
	if count == 2 || os.Getenv("DEVHUB_TEST_AUTOMATION") == "1" {
		for _, id := range ids {
			var clip struct{ Text string }
			c.tool("clipboard", map[string]any{"machine": id + "/client", "action": "get", "timeout_seconds": 120}, &clip)
			if clip.Text != "联调 "+id {
				t.Fatal("剪贴板与所属环境不符", id)
			}
		}
	}
	if os.Getenv("DEVHUB_TEST_AUTOMATION") == "1" {
		testAutomation(t, c, ids[0])
	}
}

func testAutomation(t *testing.T, c client, id string) {
	t.Helper()
	target := id + "/client"
	call := func(op string, in map[string]any, out any) {
		t.Helper()
		in["machine"] = target
		c.tool(op, in, out)
	}
	var display struct{ Width, Height int }
	call("display", map[string]any{"action": "get"}, &display)
	if display.Width <= 0 || display.Height <= 0 {
		t.Fatal("无效分辨率")
	}
	call("display", map[string]any{"action": "set", "width": display.Width, "height": display.Height}, nil)
	// 专用测试窗口把输入框内容写入文件。无需依赖系统自带应用、窗口语言或固定控件坐标。
	script := `Add-Type -AssemblyName System.Windows.Forms
$form = New-Object Windows.Forms.Form
$form.Text = 'DevHub-` + id + `'
$form.Width=440
$form.Height=240
$edit = New-Object Windows.Forms.TextBox
$edit.Name='TaskInput'
$edit.AccessibleName='TaskInput'
$edit.Width=320
$button = New-Object Windows.Forms.Button
$button.Text='Save'
$button.AccessibleName='Save'
$button.Top=60
$button.Add_Click({ [IO.File]::WriteAllText('C:\DevHub\ui-result.txt',$edit.Text) })
$form.Controls.Add($edit)
$form.Controls.Add($button)
$form.TopMost=$true
[void]$form.ShowDialog()`
	var proc struct{ ID string }
	call("process_start", map[string]any{"command": script}, &proc)
	defer call("process_stop", map[string]any{"id": proc.ID}, nil)
	var list struct{ Windows []struct{ Handle int64 } }
	call("window", map[string]any{"action": "wait", "title": "DevHub-" + id, "timeout_seconds": 180}, &list)
	if len(list.Windows) != 1 || list.Windows[0].Handle == 0 {
		t.Fatal("找不到测试窗口", list)
	}
	hwnd := list.Windows[0].Handle
	call("window", map[string]any{"action": "move", "handle": hwnd, "x": 50, "y": 50, "width": 440, "height": 250}, nil)
	var controls struct {
		Controls []struct {
			Name         string
			ControlType  string `json:"control_type"`
			AutomationID string `json:"automation_id"`
		}
	}
	call("ui", map[string]any{"action": "list", "handle": hwnd, "timeout_seconds": 120}, &controls)
	var edit, button bool
	for _, c := range controls.Controls {
		edit = edit || c.ControlType == "Edit" && c.AutomationID == "TaskInput"
		button = button || c.ControlType == "Button" && c.Name == "Save"
	}
	if !edit || !button {
		t.Fatal("未识别输入框和保存按钮", controls)
	}
	call("ui", map[string]any{"action": "set_value", "handle": hwnd, "control_type": "Edit", "automation_id": "TaskInput", "text": "联调 " + id, "timeout_seconds": 120}, nil)
	call("ui", map[string]any{"action": "invoke", "handle": hwnd, "name": "Save", "control_type": "Button", "timeout_seconds": 120}, nil)
	call("log_wait", map[string]any{"path": `C:\DevHub\ui-result.txt`, "contains": "联调 " + id, "timeout_seconds": 30}, nil)
	call("mouse", map[string]any{"action": "wheel", "x": 300, "y": 200, "delta": -1}, nil)
	call("mouse", map[string]any{"action": "drag", "x": 300, "y": 200, "to_x": 320, "to_y": 205}, nil)
	call("screenshot_save", map[string]any{"path": `C:\DevHub\before.png`}, nil)
	const failed = `C:\DevHub\failed.png`
	var result struct {
		Exit int    `json:"exit_code"`
		File string `json:"failure_shot"`
	}
	call("exec", map[string]any{"command": "exit 17", "failure_shot": failed, "timeout_seconds": 120}, &result)
	if result.File != failed || result.Exit != 17 {
		t.Fatal("命令失败后没有保留截图", result)
	}
}
