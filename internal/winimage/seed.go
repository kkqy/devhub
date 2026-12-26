// Package winimage 负责生成 Windows 安装辅助光盘和与安装虚拟机交互。
package winimage

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed Autounattend.xml
var answer string

//go:embed DevHubInstall.cmd
var install string

//go:embed StartWorker.cmd
var startup string

//go:embed ActivateEvaluation.cmd
var activateEvaluation string

type Setup struct {
	Language string
	Index    int
	Password string
	Activate bool
}

func Password() string { return "Dh9!" + rand.Text() }

// 应答文件只随制作任务挂载，系统验证和正式克隆时均不连接此光盘。
func Seed(ctx context.Context, dir, worker string, s Setup) error {
	if _, err := os.Stat(worker); err != nil {
		return fmt.Errorf("找不到 Windows Worker，%w", err)
	}
	seed, err := os.MkdirTemp(dir, "seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(seed)
	if s.Language != "zh-CN" && s.Language != "en-US" {
		return fmt.Errorf("不支持安装语言 %s", s.Language)
	}
	var xml strings.Builder
	t, err := template.New("setup").Parse(answer)
	if err != nil {
		return err
	}
	if err = t.Execute(&xml, s); err != nil {
		return err
	}
	files := map[string]string{"Autounattend.xml": xml.String(), "DevHubInstall.cmd": install, "StartWorker.cmd": startup}
	if s.Activate {
		files["ActivateEvaluation.cmd"] = activateEvaluation
	}
	for file, body := range files {
		data := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
		if err := os.WriteFile(filepath.Join(seed, file), []byte(data), 0600); err != nil {
			return err
		}
	}
	// Joliet 保留 Windows 所需的完整文件名。
	cmd := exec.CommandContext(ctx, "xorriso", "-as", "mkisofs", "-J", "-iso-level", "3", "-V", "DEVHUB", "-o", filepath.Join(dir, "answer.iso"), "-graft-points", "/="+seed, "/devhub-worker.exe="+worker)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("制作辅助光盘失败，%w %s", err, out)
	}
	return nil
}
