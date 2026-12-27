package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"
	"unicode/utf8"
)

const maxOutput = 1 << 20

// 分页或截断时保留完整的 UTF-8 字符，避免把跨页的中文变成替换符。
func completeText(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	i := len(b) - 1
	for i > max(0, len(b)-utf8.UTFMax) && !utf8.RuneStart(b[i]) {
		i--
	}
	if !utf8.FullRune(b[i:]) {
		return b[:i]
	}
	return b
}

// 持续接收进程输出。只保留一页供前台命令返回，不让管道提前关闭影响退出码。
type commandOutput struct {
	data      bytes.Buffer
	truncated bool
}

func (o *commandOutput) Write(p []byte) (int, error) {
	keep := min(len(p), maxOutput-o.data.Len())
	o.data.Write(p[:keep])
	if keep < len(p) {
		o.truncated = true
	}
	return len(p), nil
}

// 只检查追加的内容，块与块之间重复读取关键词长度减一的字节，允许中文或关键词跨块。
func waitLog(ctx context.Context, path, contains string) error {
	needle := []byte(contains)
	buf := make([]byte, (64<<10)+len(needle))
	tick := time.Tick(250 * time.Millisecond)
	var last os.FileInfo
	var pos int64
	for {
		f, err := os.Open(path)
		if err == nil {
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				f.Close()
				if err != nil {
					return err
				}
				return errors.New("请选择普通日志文件")
			}
			if last == nil || !os.SameFile(last, info) || info.Size() < last.Size() || info.Size() == last.Size() && !info.ModTime().Equal(last.ModTime()) {
				pos = 0
			}
			last = info
			if len(needle) == 0 {
				return f.Close()
			}
			for pos < info.Size() && ctx.Err() == nil {
				n, readErr := f.ReadAt(buf, pos)
				if readErr != nil && !errors.Is(readErr, io.EOF) {
					f.Close()
					return readErr
				}
				if bytes.Contains(buf[:n], needle) {
					return f.Close()
				}
				pos = max(0, pos+int64(n-len(needle)+1))
				if n < len(buf) {
					break
				}
			}
			f.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("等待日志超时")
		case <-tick:
		}
	}
}
