package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func command(ctx context.Context, s string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NonInteractive", "-NoProfile", "-Command", "[Console]::OutputEncoding = [Text.Encoding]::UTF8; "+s)
	// 只去掉 PowerShell 控制台。HideWindow 还会隐藏脚本创建的首个桌面窗口。
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.Cancel = func() error { return stop(cmd) }
	return cmd
}
func stop(cmd *exec.Cmd) error {
	kill := exec.Command("taskkill.exe", "/PID", fmt.Sprint(cmd.Process.Pid), "/T", "/F")
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return kill.Run()
}

// 制作基盘需要完整关机。直接调用系统程序，给 Worker 留出返回命令结果的时间。
func shutdown(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "shutdown.exe", "/s", "/t", "15")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

var user32 = syscall.NewLazyDLL("user32.dll")
var gdi32 = syscall.NewLazyDLL("gdi32.dll")

func init() {
	user32.NewProc("SetProcessDPIAware").Call()
}

// Windows x64 的 INPUT 含四字节对齐填充和 32 字节的鼠标、键盘事件联合体。
type winInput struct {
	Kind uint32
	Pad  uint32
	Data [8]uint32
}

func desktop(op string, in input) error {
	var events []winInput
	switch op {
	case "mouse":
		ok, _, _ := user32.NewProc("SetCursorPos").Call(uintptr(in.X), uintptr(in.Y))
		if ok == 0 {
			return errors.New("当前桌面无法移动指针")
		}
		if in.Action == "move" {
			return nil
		}
		down, up := uint32(2), uint32(4)
		if in.Action == "right" || in.Button == "right" {
			down, up = 8, 16
		}
		if in.Button == "middle" {
			down, up = 32, 64
		}
		press := winInput{Data: [8]uint32{3: down}}
		release := winInput{Data: [8]uint32{3: up}}
		switch in.Action {
		case "click", "right":
			events = []winInput{press, release}
		case "double":
			events = []winInput{press, release, press, release}
		case "down":
			events = []winInput{press}
		case "up":
			events = []winInput{release}
		case "wheel":
			events = []winInput{{Data: [8]uint32{2: uint32(120 * in.Delta), 3: 0x800}}}
		case "drag":
			send := user32.NewProc("SendInput")
			if n, _, _ := send.Call(1, uintptr(unsafe.Pointer(&press)), unsafe.Sizeof(press)); n == 0 {
				return errors.New("无法按下鼠标")
			}
			for i := 1; i <= 16; i++ {
				user32.NewProc("SetCursorPos").Call(uintptr(in.X+(in.ToX-in.X)*i/16), uintptr(in.Y+(in.ToY-in.Y)*i/16))
				time.Sleep(12 * time.Millisecond)
			}
			events = []winInput{release}
		default:
			return errors.New("不支持的鼠标操作")
		}
	case "type_text":
		for _, u := range utf16.Encode([]rune(in.Text)) {
			events = append(events, winInput{Kind: 1, Data: [8]uint32{uint32(u) << 16, 4}}, winInput{Kind: 1, Data: [8]uint32{uint32(u) << 16, 6}})
		}
	case "keyboard":
		keys := map[string]uint32{"CTRL": 17, "CONTROL": 17, "SHIFT": 16, "ALT": 18, "WIN": 91, "ENTER": 13, "ESC": 27, "ESCAPE": 27, "BACKSPACE": 8, "SPACE": 32, "TAB": 9, "DELETE": 46, "INSERT": 45, "PAGEUP": 33, "PAGEDOWN": 34, "UP": 38, "DOWN": 40, "LEFT": 37, "RIGHT": 39, "HOME": 36, "END": 35}
		for i := range 12 {
			keys[fmt.Sprintf("F%d", i+1)] = uint32(112 + i)
		}
		for _, k := range in.Keys {
			key := strings.ToUpper(k)
			code := keys[key]
			if len(key) == 1 && ((key[0] >= 'A' && key[0] <= 'Z') || (key[0] >= '0' && key[0] <= '9')) {
				code = uint32(key[0])
			}
			if code == 0 {
				return fmt.Errorf("不支持的按键 %s", key)
			}
			events = append(events, winInput{Kind: 1, Data: [8]uint32{code}})
		}
		for i := len(events) - 1; i >= 0; i-- {
			e := events[i]
			e.Data[1] = 2
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return errors.New("输入内容为空")
	}
	n, _, _ := user32.NewProc("SendInput").Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	if int(n) != len(events) {
		return errors.New("未能提交全部输入，请确认交互桌面和应用权限")
	}
	return nil
}

// 主屏幕采用自上而下的 32 位 DIB，坐标与 SetCursorPos 一致。
func screen() ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	metrics := user32.NewProc("GetSystemMetrics")
	w, _, _ := metrics.Call(0)
	h, _, _ := metrics.Call(1)
	src, _, _ := user32.NewProc("GetDC").Call(0)
	if src == 0 || w == 0 || h == 0 {
		return nil, errors.New("没有可用主屏幕")
	}
	defer user32.NewProc("ReleaseDC").Call(0, src)
	dc, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(src)
	if dc == 0 {
		return nil, errors.New("无法创建设备上下文")
	}
	defer gdi32.NewProc("DeleteDC").Call(dc)
	header := [10]int32{40, int32(w), -int32(h), 1 | (32 << 16)}
	var pixels unsafe.Pointer
	bitmap, _, _ := gdi32.NewProc("CreateDIBSection").Call(src, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 || pixels == nil {
		return nil, errors.New("无法分配截图位图")
	}
	defer gdi32.NewProc("DeleteObject").Call(bitmap)
	selectObject := gdi32.NewProc("SelectObject")
	old, _, _ := selectObject.Call(dc, bitmap)
	defer selectObject.Call(dc, old)
	ok, _, _ := gdi32.NewProc("BitBlt").Call(dc, 0, 0, w, h, src, 0, 0, 0x40cc0020)
	if ok == 0 {
		return nil, errors.New("当前会话无法截图，请检查是否登录并解锁桌面")
	}
	gdi32.NewProc("GdiFlush").Call()
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	srcPixels := unsafe.Slice((*byte)(pixels), len(img.Pix))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = srcPixels[i+2], srcPixels[i+1], srcPixels[i], 255
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

//go:embed automation.ps1
var automation string

// DEVMODEW 的显示模式字段与打印设备字段共用联合体，这里仅声明需要读写的部分。
type displayMode struct {
	Device                    [32]uint16
	Spec, Driver, Size, Extra uint16
	Fields                    uint32
	Data                      [96]byte
	Width, Height             uint32
	Tail                      [40]byte
}

func automate(ctx context.Context, op string, in input) (any, error) {
	if op == "display" {
		var mode displayMode
		mode.Size = uint16(unsafe.Sizeof(mode))
		if ok, _, _ := user32.NewProc("EnumDisplaySettingsW").Call(0, 0xffffffff, uintptr(unsafe.Pointer(&mode))); ok == 0 {
			return nil, errors.New("无法读取显示设置")
		}
		if in.Action == "set" {
			if in.Width <= 0 || in.Height <= 0 {
				return nil, errors.New("请填写屏幕宽高")
			}
			mode.Width, mode.Height = uint32(in.Width), uint32(in.Height)
			mode.Fields = 0x80000 | 0x100000
			if result, _, _ := user32.NewProc("ChangeDisplaySettingsW").Call(uintptr(unsafe.Pointer(&mode)), 0); result != 0 {
				return nil, fmt.Errorf("切换分辨率失败，显示驱动返回 %d", int32(result))
			}
		} else if in.Action != "get" {
			return nil, errors.New("显示操作仅支持 get 或 set")
		}
		return map[string]uint32{"width": mode.Width, "height": mode.Height}, nil
	}
	if op == "window" && (in.Action == "activate" || in.Action == "move") {
		hwnd := uintptr(in.Handle)
		if valid, _, _ := user32.NewProc("IsWindow").Call(hwnd); valid == 0 {
			return nil, errors.New("无效的窗口句柄")
		}
		if in.Action == "activate" {
			if minimized, _, _ := user32.NewProc("IsIconic").Call(hwnd); minimized != 0 {
				user32.NewProc("ShowWindowAsync").Call(hwnd, 9)
			}
			if ok, _, _ := user32.NewProc("SetForegroundWindow").Call(hwnd); ok == 0 {
				return nil, errors.New("系统未允许激活此窗口")
			}
		} else {
			flags := uintptr(4 | 16)
			if in.Width <= 0 || in.Height <= 0 {
				flags |= 1
			}
			if ok, _, _ := user32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(in.X), uintptr(in.Y), uintptr(in.Width), uintptr(in.Height), flags); ok == 0 {
				return nil, errors.New("无法调整窗口位置")
			}
		}
		return map[string]bool{"ok": true}, nil
	}
	// 参数与脚本分开传递，窗口标题、中文和换行均无需拼入命令行。
	payload, err := json.Marshal(map[string]any{"op": op, "args": in})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NoLogo", "-NonInteractive", "-STA", "-Command", automation)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(payload))
	result, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("等待桌面操作超时")
	}
	if err != nil {
		if len(result) > 0 {
			return nil, errors.New(strings.TrimSpace(string(result)))
		}
		return nil, fmt.Errorf("执行桌面操作失败，%w", err)
	}
	if !json.Valid(result) {
		return nil, errors.New("未收到有效的桌面结果")
	}
	return json.RawMessage(result), nil
}
