package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReadAcrossUTF8Boundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "任务日志")
	log := strings.Repeat("行", (64<<10)/3) + "中文内容\n"
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := readChunk(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := readChunk(path, first["next_offset"].(int64))
	if err != nil {
		t.Fatal(err)
	}
	if first["text"].(string) != strings.Repeat("行", (64<<10)/3) || second["text"] != "中文内容\n" {
		t.Fatalf("字符被截断，第二页为 %q", second["text"])
	}
}

func TestWaitLogAcrossBlocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "联调.log")
	const needle = "已就绪"
	content := strings.Repeat("a", (64<<10)+len(needle)-1) + needle
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := waitLog(ctx, path, needle); err != nil {
		t.Fatal(err)
	}
}

func TestCommandTruncationKeepsExitCode(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("使用 Linux Shell 验证大输出")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "out"), []byte(strings.Repeat("x", maxOutput-1)+"中文结尾"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := new(worker).invoke(t.Context(), "exec", input{Command: "cat out; echo done >&2; exit 19", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	out := v.(map[string]any)
	if out["exit_code"] != 19 || out["truncated"] != true || len(out["output"].(string)) != maxOutput-1 {
		t.Fatalf("命令输出异常，退出码 %v，截断 %v，长度 %d", out["exit_code"], out["truncated"], len(out["output"].(string)))
	}
}

func TestFileChangesKeepExistingData(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "原文件"), filepath.Join(dir, "目标文件")
	for _, path := range []string{src, dst} {
		if err := os.WriteFile(path, []byte(path), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fileOperation("file_move", input{Path: src, Destination: dst}); err == nil {
		t.Fatal("移动文件覆盖了已有目标")
	}
	if _, err := fileOperation("file_delete", input{Path: dir}); err == nil {
		t.Fatal("删除非空目录应当失败")
	}
	for _, path := range []string{src, dst} {
		if data, err := os.ReadFile(path); err != nil || string(data) != path {
			t.Fatal("原有文件被改动", path, err)
		}
	}
}
