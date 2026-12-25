package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
