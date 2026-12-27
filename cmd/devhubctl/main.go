// devhubctl 在开发机上比较项目文件。二进制数据通过 HTTP 流传输，不经过模型上下文。
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"devhub/internal/workspace"
)

const usage = `用法
  devhubctl sync 环境ID/角色 本地目录 目标目录
  devhubctl diff 环境ID/角色 本地目录 目标目录
  devhubctl upload 环境ID/角色 本地文件 目标文件
  devhubctl download 环境ID/角色 远程文件 本地文件
  devhubctl collect 环境ID/角色 远程目录 本地.zip [相对路径 ...]

在命令前传 -url，或设置 DEVHUB_URL 和 DEVHUB_TOKEN。用 -exclude 指定额外的排除模式，用逗号分隔。`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, out io.Writer) error {
	opts := flag.NewFlagSet("devhubctl", flag.ContinueOnError)
	opts.Usage = func() { fmt.Fprintln(opts.Output(), usage) }
	hub := opts.String("url", cmp.Or(os.Getenv("DEVHUB_URL"), "http://127.0.0.1:8080"), "DevHub 地址")
	exclude := opts.String("exclude", "", "额外排除的模式")
	if err := opts.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if opts.NArg() < 4 || opts.NArg() > 4 && opts.Arg(0) != "collect" {
		return errors.New(usage)
	}
	op, ref, src, dst := opts.Arg(0), opts.Arg(1), opts.Arg(2), opts.Arg(3)
	base := strings.TrimSuffix(*hub, "/") + "/api/machines/" + url.PathEscape(ref)
	call := func(method, suffix string, in io.Reader, output io.Writer) error {
		req, err := http.NewRequest(method, base+suffix, in)
		if err != nil {
			return err
		}
		if token := os.Getenv("DEVHUB_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
			return fmt.Errorf("DevHub 返回 %s，%s", res.Status, strings.TrimSpace(string(b)))
		}
		_, err = io.Copy(output, res.Body)
		return err
	}
	switch op {
	case "sync", "diff":
		skip := []string{".git", ".env", ".env.*", ".tmp", "node_modules"}
		if *exclude != "" {
			skip = append(skip, strings.Split(*exclude, ",")...)
		}
		files, err := workspace.Manifest(src, skip)
		if err != nil {
			return err
		}
		data, err := json.Marshal(map[string]any{"path": dst, "manifest": files})
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		if err = call("POST", "/invoke/workspace_diff", bytes.NewReader(data), &buf); err != nil {
			return err
		}
		var diff workspace.Diff
		if err = json.Unmarshal(buf.Bytes(), &diff); err != nil {
			return err
		}
		if op == "diff" || len(diff.Changed) == 0 {
			return json.NewEncoder(out).Encode(diff)
		}
		// 服务端返回的路径必须在发送过的本地清单内。
		allowed := map[string]bool{}
		for _, f := range files {
			allowed[f.Path] = true
		}
		for _, name := range diff.Changed {
			if !allowed[name] {
				return errors.New("服务器请求了清单以外的文件")
			}
		}
		pr, pw := io.Pipe()
		packed := make(chan error, 1)
		go func() {
			err := workspace.Pack(pw, src, diff.Changed)
			pw.CloseWithError(err)
			packed <- err
		}()
		err = call("PUT", "/workspace?path="+url.QueryEscape(dst), pr, out)
		pr.Close()
		return errors.Join(err, <-packed)
	case "upload":
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return call("PUT", "/file?path="+url.QueryEscape(dst), f, out)
	case "collect", "download":
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return fmt.Errorf("请选用新的本地文件名，%w", err)
		}
		if op == "collect" {
			payload, _ := json.Marshal(map[string]any{"path": src, "paths": opts.Args()[4:]})
			err = call("POST", "/artifacts", bytes.NewReader(payload), f)
		} else {
			err = call("GET", "/file?path="+url.QueryEscape(src), nil, f)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(dst)
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"path": dst})
	default:
		return errors.New(usage)
	}
}
