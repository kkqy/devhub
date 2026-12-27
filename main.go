// DevHub 为浏览器和智能体提供同一个 HTTP 入口。
package main

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"devhub/internal/hub"
)

//go:embed web/*
var assets embed.FS

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	mode := "serve"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	if mode != "serve" && mode != "demo" && mode != "runtime" && mode != "node" && mode != "backup" {
		return errors.New("使用 devhub serve、devhub runtime、devhub node、devhub backup 或 devhub demo")
	}
	listen := cmp.Or(os.Getenv("DEVHUB_LISTEN"), "127.0.0.1:8080")
	token := os.Getenv("DEVHUB_TOKEN")
	socket := os.Getenv("DEVHUB_RUNTIME_SOCKET")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir := cmp.Or(os.Getenv("DEVHUB_DATA"), "data")
	if mode == "backup" {
		file, err := hub.Backup(ctx, dir)
		if err != nil {
			return err
		}
		fmt.Println(file)
		return nil
	}
	var handler http.Handler
	if mode == "node" {
		key := os.Getenv("DEVHUB_NODE_TOKEN")
		if key == "" {
			return errors.New("独立节点必须配置 DEVHUB_NODE_TOKEN")
		}
		engine := hub.NewDocker(cmp.Or(os.Getenv("DEVHUB_DOCKER_SOCKET"), "/var/run/docker.sock"), cmp.Or(os.Getenv("DEVHUB_IMAGES"), "images"), cmp.Or(os.Getenv("DEVHUB_VM_IMAGE"), "devhub-runtime:local"), cmp.Or(os.Getenv("DEVHUB_WORKER"), "./devhub-worker"))
		handler = hub.NodeHandler(engine, key)
	} else if mode == "serve" && socket != "" {
		handler = proxy(socket)
	} else {
		templates, err := hub.LoadTemplates(cmp.Or(os.Getenv("DEVHUB_TEMPLATES"), "templates"))
		if err != nil {
			return err
		}
		var h *hub.Hub
		if mode == "demo" {
			h, err = hub.Demo(templates)
		} else {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return err
			}
			engine := hub.NewDocker(
				cmp.Or(os.Getenv("DEVHUB_DOCKER_SOCKET"), "/var/run/docker.sock"),
				cmp.Or(os.Getenv("DEVHUB_IMAGES"), "images"),
				cmp.Or(os.Getenv("DEVHUB_VM_IMAGE"), "devhub-runtime:local"),
				cmp.Or(os.Getenv("DEVHUB_WORKER"), "./devhub-worker"),
			)
			h, err = hub.Open(filepath.Join(dir, "devhub.db"), engine, templates)
		}
		if err != nil {
			return err
		}
		monitored := make(chan struct{})
		go func() {
			defer close(monitored)
			h.Monitor(ctx)
		}()
		defer func() {
			stop()
			<-monitored
			h.Close()
		}()
		handler = h.Handler()
	}
	var ln net.Listener
	var err error
	if mode == "runtime" {
		if socket == "" {
			return errors.New("请设置 DEVHUB_RUNTIME_SOCKET")
		}
		if info, err := os.Stat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			if err := os.Remove(socket); err != nil {
				return err
			}
		}
		ln, err = net.Listen("unix", socket)
	} else {
		ln, err = net.Listen("tcp", listen)
		if mode != "node" {
			accounts, err := hub.Accounts(token, os.Getenv("DEVHUB_ACCOUNTS"))
			if err != nil {
				return err
			}
			handler = publicWithAccounts(handler, accounts)
		}
	}
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("DevHub %s 已启动，监听 %s", mode, ln.Addr())
	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		stopped <- server.Shutdown(context.Background())
	}()
	err = server.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return <-stopped
	}
	return err
}

func proxy(socket string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme = "http"
			r.Out.URL.Host = "devhub"
			r.Out.Host = r.In.Host
			// 身份由网关决定，向运行端转发时从已验证的请求中重新写入。
			if value := r.In.Header.Get(hub.IdentityHeader); value != "" {
				r.Out.Header.Set(hub.IdentityHeader, value)
				r.Out.Header.Set("X-DevHub-Auth", "enabled")
			}
		},
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"error":"暂时无法连接 DevHub 运行服务"}`)
		},
	}
}

func public(handler http.Handler, token string) http.Handler {
	accounts, _ := hub.Accounts(token, "")
	return publicWithAccounts(handler, accounts)
}

func publicWithAccounts(handler http.Handler, accounts []hub.Account) http.Handler {
	mux := http.NewServeMux()
	private := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !hub.Authenticate(r, accounts) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"请输入有效的访问令牌"}`)
			return
		}
		handler.ServeHTTP(w, r)
	})
	mux.Handle("/api/", private)
	mux.Handle("/mcp", private)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	files, _ := fs.Sub(assets, "web")
	mux.Handle("/", http.FileServerFS(files))
	return mux
}
