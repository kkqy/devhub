// Worker 在容器内运行或随虚拟机镜像启动。call 模式只连接本机端口。
package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"devhub/internal/workspace"
)

const port = ":17671"

type input struct {
	FailureShot   string `json:"failure_shot"`
	ToX           int    `json:"to_x"`
	ToY           int    `json:"to_y"`
	Delta         int
	Button        string
	Handle        int64
	Width, Height int
	Title, Name   string
	AutomationID  string `json:"automation_id"`
	ControlType   string `json:"control_type"`
	Base64        string
	Executable    bool
	Manifest      []workspace.Entry
	Files         []workspace.Change
	Paths         []string
	Output        string
	Destination   string
	Limit         int
	Command       string
	Dir           string
	Timeout       int `json:"timeout_seconds"`
	ID            string
	Offset        int64
	Path          string
	Contains      string
	Address       string
	Action        string
	X, Y          int
	Text          string
	Keys          []string
}

type job struct {
	cmd      *exec.Cmd
	log      string
	status   int
	finished bool
}
type worker struct {
	mu   sync.Mutex
	jobs map[string]*job
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("请指定 serve（容器）或 guest（虚拟机）")
	}
	w := &worker{jobs: map[string]*job{}}
	switch args[0] {
	case "call", "ping":
		op, path := "ping", ""
		var body io.Reader
		if args[0] == "call" {
			if len(args) != 3 {
				return errors.New("请指定操作和路径")
			}
			op, path = args[1], args[2]
			body = os.Stdin
		}
		response, err := http.Post("http://127.0.0.1"+port+"/"+op+"?path="+url.QueryEscape(path), "application/octet-stream", body)
		if err != nil {
			return errors.New("Worker 尚未就绪，请确认目标系统已启动 Worker")
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			b, _ := io.ReadAll(response.Body)
			return errors.New(strings.TrimSpace(string(b)))
		}
		_, err = io.Copy(os.Stdout, response.Body)
		return err
	case "serve", "guest":
		addr := "127.0.0.1" + port
		if args[0] == "guest" {
			addr = port
		}
		if len(args) > 1 {
			cmd := exec.Command(args[1], args[2:]...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() {
				if err := cmd.Wait(); err != nil {
					log.Print(err)
					os.Exit(1)
				}
				os.Exit(0)
			}()
		}
		log.Println("DevHub Worker 已启动")
		return http.ListenAndServe(addr, w)
	default:
		return errors.New("不支持的运行模式")
	}
}

func (w *worker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/")
	var err error
	switch op {
	case "ping":
		fmt.Fprintln(rw, "ok")
	case "shutdown":
		err = shutdown(r.Context())
	case "upload":
		path := r.URL.Query().Get("path")
		err = os.MkdirAll(filepath.Dir(path), 0755)
		if err == nil {
			var file *os.File
			file, err = os.Create(path)
			if err == nil {
				_, err = io.Copy(file, r.Body)
				err = errors.Join(err, file.Close())
			}
		}
	case "download":
		var file *os.File
		file, err = os.Open(r.URL.Query().Get("path"))
		if err == nil {
			defer file.Close()
			info, e := file.Stat()
			if e != nil {
				err = e
				break
			}
			if !info.Mode().IsRegular() {
				err = errors.New("请选择普通文件")
				break
			}
			rw.Header().Set("Content-Length", fmt.Sprint(info.Size()))
			if _, err = io.Copy(rw, file); err != nil {
				panic(http.ErrAbortHandler)
			}
		}
	case "sync":
		var report workspace.Report
		report, err = workspace.Apply(r.URL.Query().Get("path"), r.Body, nil)
		if err == nil {
			_ = json.NewEncoder(rw).Encode(report)
		}
	case "collect":
		var in input
		if err = json.NewDecoder(r.Body).Decode(&in); err == nil {
			out := &zipResponse{ResponseWriter: rw}
			err = workspace.Collect(out, in.Path, in.Paths, "")
			if err != nil && out.started {
				panic(http.ErrAbortHandler)
			}
		}
	case "screenshot":
		var png []byte
		png, err = screen()
		if err == nil {
			rw.Header().Set("Content-Type", "image/png")
			_, _ = rw.Write(png)
		}
	default:
		var in input
		if err = json.NewDecoder(r.Body).Decode(&in); err == nil {
			var out any
			out, err = w.invoke(r.Context(), op, in)
			if err == nil {
				_ = json.NewEncoder(rw).Encode(out)
			}
		}
	}
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
	}
}

func readChunk(path string, offset int64) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	const chunk = 64 << 10
	b, err := io.ReadAll(io.LimitReader(f, chunk))
	if err != nil {
		return nil, err
	}
	if len(b) == chunk {
		b = completeText(b)
	}
	return map[string]any{"text": string(b), "offset": offset, "next_offset": offset + int64(len(b))}, nil
}

func (w *worker) invoke(ctx context.Context, op string, in input) (any, error) {
	timeout := time.Duration(cmp.Or(in.Timeout, 30)) * time.Second
	switch op {
	case "exec":
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := command(ctx, in.Command)
		cmd.Dir = in.Dir
		var output commandOutput
		cmd.Stdout, cmd.Stderr = &output, &output
		err := cmd.Run()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exited *exec.ExitError
		if err != nil && !errors.As(err, &exited) {
			return nil, err
		}
		text := output.data.Bytes()
		if output.truncated {
			text = completeText(text)
		}
		result := map[string]any{"exit_code": cmd.ProcessState.ExitCode(), "output": string(text), "truncated": output.truncated}
		if cmd.ProcessState.ExitCode() != 0 && in.FailureShot != "" {
			if err := saveScreen(in.FailureShot); err != nil {
				result["screenshot_error"] = err.Error()
			} else {
				result["failure_shot"] = in.FailureShot
			}
		}
		return result, nil
	case "process_start":
		if err := os.MkdirAll(".tmp", 0755); err != nil {
			return nil, err
		}
		id := rand.Text()
		path := filepath.Join(".tmp", id+".log")
		f, err := os.Create(path)
		if err != nil {
			return nil, err
		}
		c := command(context.Background(), in.Command)
		c.Dir = in.Dir
		c.Stdout = io.MultiWriter(f, os.Stdout)
		c.Stderr = c.Stdout
		if err := c.Start(); err != nil {
			f.Close()
			return nil, err
		}
		p := &job{cmd: c, log: path}
		w.mu.Lock()
		w.jobs[id] = p
		w.mu.Unlock()
		go func() {
			_ = c.Wait()
			f.Close()
			w.mu.Lock()
			p.finished, p.status = true, c.ProcessState.ExitCode()
			w.mu.Unlock()
		}()
		return map[string]any{"id": id, "pid": c.Process.Pid}, nil
	case "process_read", "process_stop":
		w.mu.Lock()
		p := w.jobs[in.ID]
		if p == nil {
			w.mu.Unlock()
			return nil, errors.New("进程不存在")
		}
		done, code := p.finished, p.status
		w.mu.Unlock()
		if op == "process_stop" {
			if !done {
				if err := stop(p.cmd); err != nil {
					return nil, err
				}
			}
			return map[string]bool{"stopped": true}, nil
		}
		result, err := readChunk(p.log, in.Offset)
		if err != nil {
			return nil, err
		}
		result["finished"] = done
		if done {
			result["exit_code"] = code
		}
		return result, nil
	case "capture":
		if err := saveScreen(in.Path); err != nil {
			return nil, err
		}
		return map[string]string{"path": in.Path}, nil
	case "version":
		features := []string{"sync", "artifacts", "files", "process"}
		if platform == "windows" {
			features = append(features, "window", "ui", "clipboard", "display", "screenshot", "mouse", "keyboard")
		}
		return map[string]any{"version": version, "platform": platform, "features": features}, nil
	case "file_upload", "file_list", "file_mkdir", "file_move", "file_delete", "workspace_sync", "workspace_diff", "artifact_collect", "file_download":
		return fileOperation(op, in)
	case "file_read":
		return readChunk(in.Path, in.Offset)
	case "log_wait":
		wait, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := waitLog(wait, in.Path, in.Contains); err != nil {
			return nil, err
		}
		return map[string]bool{"matched": true}, nil
	case "network_check":
		conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", in.Address)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		return map[string]any{"remote": conn.RemoteAddr().String(), "connected": true}, nil
	case "window", "display", "clipboard", "ui":
		run, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return automate(run, op, in)
	case "keyboard", "mouse", "type_text":
		if err := desktop(op, in); err != nil {
			return nil, err
		}
		return map[string]bool{"submitted": true}, nil
	default:
		return nil, errors.New("不支持该操作")
	}
}
