package main

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"devhub/internal/workspace"
)

const version = "0.2.0"
const platform = runtime.GOOS

type zipResponse struct {
	http.ResponseWriter
	started bool
}

func (w *zipResponse) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}

func fileOperation(op string, in input) (any, error) {
	if in.Path == "" {
		return nil, errors.New("请填写文件或目录路径")
	}
	switch op {
	case "file_upload":
		return workspace.Apply(filepath.Dir(in.Path), nil, []workspace.Change{{Path: filepath.Base(in.Path), Base64: in.Base64, Executable: in.Executable}})
	case "file_mkdir":
		if err := os.MkdirAll(in.Path, 0755); err != nil {
			return nil, err
		}
		return map[string]string{"path": in.Path}, nil
	case "file_move":
		if in.Destination == "" {
			return nil, errors.New("请填写目标路径")
		}
		if _, err := os.Lstat(in.Destination); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				return nil, errors.New("目标已存在，请使用新的文件或目录名")
			}
			return nil, err
		}
		if err := os.Rename(in.Path, in.Destination); err != nil {
			return nil, err
		}
		return map[string]string{"path": in.Destination}, nil
	case "file_delete":
		// 只移除单个文件或空目录，保留非空目录里的其他测试数据。
		if err := os.Remove(in.Path); err != nil {
			return nil, err
		}
		return map[string]bool{"deleted": true}, nil
	case "file_list":
		items, err := workspace.List(in.Path)
		return map[string]any{"entries": items}, err
	case "workspace_diff":
		return workspace.Compare(in.Path, in.Manifest)
	case "workspace_sync":
		return workspace.Apply(in.Path, nil, in.Files)
	case "file_download":
		if in.Offset < 0 {
			return nil, errors.New("偏移量不能小于零")
		}
		f, err := os.Open(in.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("请选择普通文件")
		}
		if in.Limit <= 0 || in.Limit > 1<<20 {
			in.Limit = 256 << 10
		}
		data := make([]byte, in.Limit)
		n, err := f.ReadAt(data, in.Offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		next := in.Offset + int64(n)
		return map[string]any{"base64": base64.StdEncoding.EncodeToString(data[:n]), "next_offset": next, "eof": next >= info.Size(), "size": info.Size()}, nil
	case "artifact_collect":
		if !strings.EqualFold(filepath.Ext(in.Output), ".zip") {
			return nil, errors.New("请填写新的 .zip 输出文件名")
		}
		dst, err := filepath.Abs(in.Output)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		err = workspace.Collect(f, in.Path, in.Paths, dst)
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(dst)
			return nil, err
		}
		info, err := os.Stat(dst)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": dst, "size": info.Size()}, nil
	}
	return nil, errors.New("不支持的文件操作")
}

func saveScreen(dst string) error {
	if !strings.EqualFold(filepath.Ext(dst), ".png") {
		return errors.New("截图请使用新的 .png 文件名")
	}
	data, err := screen()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}
