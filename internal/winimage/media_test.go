package winimage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 中断时保留已收到的字节，之后即使进程重启，也能只通过磁盘上的记录恢复下载。
func TestResumeDownload(t *testing.T) {
	data := bytes.Repeat([]byte{17}, 3<<20)
	copy(data[16*2048+1:], "NSR03")
	for _, scenario := range []string{"续传", "网络中断", "重新下载", "错误区间"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			start := int64(1 << 20)
			if scenario == "网络中断" {
				// 模拟已下载完整分块后，连接在下一个分块中途关闭。
				start += 321
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"v1"`)
				if r.Header.Get("Range") == "" {
					w.Header().Set("Content-Length", fmt.Sprint(len(data)))
					if scenario == "网络中断" {
						_, _ = w.Write(data[:start])
						return
					}
					_, _ = w.Write(data)
					return
				}
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", start) || r.Header.Get("If-Range") != `"v1"` {
					t.Errorf("续传请求字段错误 %v", r.Header)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if scenario == "重新下载" {
					w.Header().Set("ETag", `"v2"`)
					updated := bytes.Clone(data)
					updated[0] = 42
					_, _ = w.Write(updated)
					return
				}
				offset := start
				if scenario == "错误区间" {
					offset--
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(data)-1, len(data)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[offset:])
			}))
			defer server.Close()
			src := Source{ID: "windows", Link: server.URL}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := Download(ctx, dir, src, func(n, _ int64) {
				if scenario != "网络中断" && n >= start {
					cancel()
				}
			})
			if err == nil {
				t.Fatal("下载中断后仍然发布了文件")
			}
			if scenario == "网络中断" && !strings.Contains(err.Error(), "继续下载") {
				t.Fatalf("未提示如何恢复下载，%v", err)
			}
			part := PartPath(dir, src)
			if info, err := os.Stat(part); err != nil || info.Size() != start {
				t.Fatalf("暂停时的分片 %v %v", info, err)
			}
			err = Download(t.Context(), dir, src, func(int64, int64) {})
			target := filepath.Join(dir, src.ID+".iso")
			if scenario == "错误区间" {
				if err == nil {
					t.Fatal("不应把错误区间写到现有分片")
				}
				if info, err := os.Stat(part); err != nil || info.Size() != start {
					t.Fatal("破坏了暂停的分片")
				}
				if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("错误发布了介质")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := bytes.Clone(data)
			if scenario == "重新下载" {
				want[0] = 42
			}
			if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("下载内容不完整或混用了两个版本 %v", err)
			}
			if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("下载完成后仍有未完成的分片")
			}
		})
	}
}
