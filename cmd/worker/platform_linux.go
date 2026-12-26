package main

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

func command(ctx context.Context, s string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", s)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return stop(cmd) }
	return cmd
}
func stop(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
func shutdown(context.Context) error {
	return errors.New("制作基盘的关机操作仅适用于 Windows")
}
func screen() ([]byte, error)     { return nil, errors.New("截图仅适用于 Windows 桌面") }
func desktop(string, input) error { return errors.New("桌面操作仅适用于 Windows") }
