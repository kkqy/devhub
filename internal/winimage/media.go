package winimage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// 下载入口取自微软评估中心。客户端只提交目录 ID，不需要填写或保存临时下载地址。
type Source struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"`
	Link     string `json:"-"`
}

var Sources = []Source{
	{"win11-ltsc-zh-cn", "Windows 11 企业版 LTSC 2024 · 简体中文", "zh-CN", "https://go.microsoft.com/fwlink/?linkid=2288085&clcid=0x409&culture=en-us&country=us"},
	{"win11-zh-cn", "Windows 11 企业版 · 简体中文", "zh-CN", "https://go.microsoft.com/fwlink/?LinkId=2382601&clcid=0x409&culture=en-us&country=us"},
	{"win11-ltsc-en-us", "Windows 11 企业版 LTSC 2024 · 英语", "en-US", "https://go.microsoft.com/fwlink/?linkid=2289029&clcid=0x409&culture=en-us&country=us"},
	{"win11-en-us", "Windows 11 企业版 · 英语", "en-US", "https://go.microsoft.com/fwlink/?LinkId=2382600&clcid=0x409&culture=en-us&country=us"},
}

func Lookup(id string) (Source, error) {
	for _, s := range Sources {
		if s.ID == id {
			return s, nil
		}
	}
	return Source{}, errors.New("请选择微软提供的 Windows 版本")
}

// Windows ISO 可能是 ISO 9660 或 UDF。这里识别介质类型，不替代发行方的校验值。
func CheckISO(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [5]byte
	for i := int64(16); i < 32; i++ {
		if _, err := f.ReadAt(header[:], 2048*i+1); err != nil {
			break
		}
		switch string(header[:]) {
		case "CD001", "NSR02", "NSR03":
			return nil
		}
	}
	return errors.New("无法识别 ISO 安装介质，请选择完整的 Windows x64 ISO")
}

func PartPath(dir string, s Source) string { return filepath.Join(dir, "."+s.ID+".part") }

// 用同一文件系统中的链接发布，已有同名文件时保留原文件。
func Publish(part, target string) error {
	if err := os.Link(part, target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("名称已存在，请更换文件名")
		}
		return err
	}
	return os.Remove(part)
}

func Download(ctx context.Context, dir string, s Source, progress func(received, total int64)) error {
	part := PartPath(dir, s)
	target := filepath.Join(dir, s.ID+".iso")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Link, nil)
	if err != nil {
		return err
	}
	var offset int64
	if stat, err := os.Stat(part); err == nil && stat.Size() > 0 {
		validator, _ := os.ReadFile(part + ".validator")
		if len(validator) > 0 {
			offset = stat.Size()
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
			req.Header.Set("If-Range", string(validator))
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("微软下载连接失败，%w", err)
	}
	defer res.Body.Close()
	total := res.ContentLength
	switch res.StatusCode {
	case http.StatusOK:
		// 介质已更新或服务器没有提供范围请求，重新写入完整响应。
		offset = 0
	case http.StatusPartialContent:
		var start, end int64
		_, parseErr := fmt.Sscanf(res.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total)
		if parseErr != nil || start != offset || end < start || end+1 != total || (res.ContentLength >= 0 && res.ContentLength != total-start) {
			return errors.New("微软返回的续传范围与已下载文件不一致")
		}
	default:
		return fmt.Errorf("微软下载服务返回 %s", res.Status)
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if offset == 0 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	file, err := os.OpenFile(part, flags, 0600)
	if err != nil {
		return err
	}
	validator := res.Header.Get("ETag")
	if strings.HasPrefix(validator, "W/") {
		validator = ""
	}
	validator = cmp.Or(validator, res.Header.Get("Last-Modified"))
	if offset == 0 || validator != "" {
		if err := os.WriteFile(part+".validator", []byte(validator), 0600); err != nil {
			file.Close()
			return err
		}
	}
	progress(offset, total)
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return err
		}
		n, e := io.CopyN(file, res.Body, 1<<20)
		offset += n
		progress(offset, total)
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			file.Close()
			if errors.Is(e, io.ErrUnexpectedEOF) {
				return errors.New("微软下载连接中断，已保留进度。请点「继续下载」重试。")
			}
			return e
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	if total > 0 && offset != total {
		return errors.New("下载未完成，可继续下载")
	}
	if err := CheckISO(part); err != nil {
		return err
	}
	if err := Publish(part, target); err != nil {
		return err
	}
	return os.Remove(part + ".validator")
}
