package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

func command(ctx context.Context, s string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NonInteractive", "-NoProfile", "-Command", "[Console]::OutputEncoding = [Text.Encoding]::UTF8; "+s)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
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
		if in.Action == "right" {
			down, up = 8, 16
		}
		events = []winInput{{Data: [8]uint32{3: down}}, {Data: [8]uint32{3: up}}}
		if in.Action == "double" {
			events = append(events, events...)
		}
	case "type_text":
		for _, u := range utf16.Encode([]rune(in.Text)) {
			events = append(events, winInput{Kind: 1, Data: [8]uint32{uint32(u) << 16, 4}}, winInput{Kind: 1, Data: [8]uint32{uint32(u) << 16, 6}})
		}
	case "keyboard":
		keys := map[string]uint32{"CTRL": 17, "CONTROL": 17, "SHIFT": 16, "ALT": 18, "WIN": 91, "ENTER": 13, "ESC": 27, "ESCAPE": 27, "BACKSPACE": 8, "SPACE": 32, "TAB": 9, "DELETE": 46, "UP": 38, "DOWN": 40, "LEFT": 37, "RIGHT": 39, "HOME": 36, "END": 35}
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
