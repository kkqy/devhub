package hub

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	dockerAPI = "http://docker/v1.44"
	envLabel  = "devhub.environment"
	roleLabel = "devhub.role"
	kindLabel = "devhub.kind"
)

type Docker struct {
	socket, images, vm, worker string
	client                     *http.Client
	counters                   map[string]cpuCount
	cpu                        cpuCount
}

func NewDocker(socket, images, vm, worker string) *Docker {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	return &Docker{socket: socket, images: images, vm: vm, worker: worker, client: &http.Client{Transport: transport}}
}

type engineError struct {
	code    int
	message string
}

func (e *engineError) Error() string { return e.message }
func notFound(err error) bool        { var e *engineError; return errors.As(err, &e) && e.code == 404 }

func (d *Docker) request(ctx context.Context, method, path string, body any) (io.ReadCloser, error) {
	var r io.Reader
	mime := "application/json"
	if raw, ok := body.(io.Reader); ok {
		r, mime = raw, "application/x-tar"
	} else if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, dockerAPI+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mime)
	resp, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接 Docker 引擎，请检查服务和套接字权限")
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, dockerFailure(resp)
	}
	return resp.Body, nil
}

func dockerFailure(resp *http.Response) error {
	var failure struct{ Message string }
	_ = json.NewDecoder(resp.Body).Decode(&failure)
	return &engineError{resp.StatusCode, cmp.Or(failure.Message, resp.Status)}
}

func (d *Docker) api(ctx context.Context, method, path string, in, out any) error {
	r, err := d.request(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer r.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, r)
		return err
	}
	return json.NewDecoder(r).Decode(out)
}

func (d *Docker) List(ctx context.Context) ([]Instance, error) {
	var containers []struct {
		ID, Image, State, Status string
		Names                    []string
		Labels                   map[string]string
		Created                  int64
		NetworkSettings          struct {
			Networks map[string]struct{ IPAddress string }
		}
		Ports []struct {
			IP, Type                string
			PublicPort, PrivatePort int
		}
	}
	err := d.api(ctx, "GET", "/containers/json?all=1", nil, &containers)
	if err != nil {
		return nil, err
	}
	nodes := make([]Instance, 0, len(containers))
	for _, c := range containers {
		m := Instance{ID: c.ID, Name: c.ID, State: c.State, Status: c.Status, Image: c.Image, Created: time.Unix(c.Created, 0), Kind: cmp.Or(c.Labels[kindLabel], "container"), Role: c.Labels[roleLabel], Environment: c.Labels[envLabel]}
		if len(c.Names) > 0 {
			m.Name = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, health := range []string{"healthy", "unhealthy", "starting"} {
			if strings.Contains(c.Status, "("+health+")") || strings.Contains(c.Status, "(health: "+health+")") {
				m.Health = health
			}
		}
		for network, endpoint := range c.NetworkSettings.Networks {
			if m.Network == "" || network == "devhub-"+m.Environment {
				m.Network = network
				m.IP = endpoint.IPAddress
			}
		}
		for _, p := range c.Ports {
			port := fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
			if p.PublicPort != 0 {
				port = net.JoinHostPort(p.IP, strconv.Itoa(p.PublicPort)) + " → " + port
			}
			m.Ports = append(m.Ports, port)
		}
		nodes = append(nodes, m)
	}
	return nodes, nil
}

func (d *Docker) Network(ctx context.Context, env string) (string, error) {
	var network struct{ ID string }
	err := d.api(ctx, "POST", "/networks/create", map[string]any{
		"Name": "devhub-" + env, "Driver": "bridge", "Labels": map[string]string{envLabel: env},
	}, &network)
	return network.ID, err
}

func (d *Docker) RemoveNetwork(ctx context.Context, id, env string) error {
	var network struct {
		ID     string
		Labels map[string]string
	}
	err := d.api(ctx, "GET", "/networks/"+id, nil, &network)
	if notFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if network.ID != id || network.Labels[envLabel] != env {
		return errors.New("网络不属于当前环境")
	}
	return d.api(ctx, "DELETE", "/networks/"+id, nil, nil)
}

func (d *Docker) ensureImage(ctx context.Context, image string) error {
	var meta struct{ RepoTags []string }
	err := d.api(ctx, "GET", "/images/"+url.PathEscape(image)+"/json", nil, &meta)
	// 快照层包含原任务数据。只有通过快照权限检查的恢复流程可以引用它。
	if err == nil && slices.ContainsFunc(meta.RepoTags, func(tag string) bool { return strings.HasPrefix(tag, "devhub-snapshot:") }) {
		return errors.New("请通过环境快照创建副本，不能直接使用快照镜像")
	}
	if !notFound(err) {
		return err
	}
	repo, tag := image, "latest"
	if before, after, found := strings.Cut(image, "@"); found {
		repo, tag = before, after
	} else if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		repo, tag = image[:i], image[i+1:]
	}
	response, err := d.request(ctx, "POST", "/images/create?fromImage="+url.QueryEscape(repo)+"&tag="+url.QueryEscape(tag), nil)
	if err != nil {
		return fmt.Errorf("拉取镜像 %s 失败，%w", image, err)
	}
	defer response.Close()
	decoder := json.NewDecoder(response)
	for {
		var msg struct{ Error string }
		if err := decoder.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
	}
}

// Docker 解析绑定目录时使用的是宿主机路径。Compose 部署时从运行端自身的挂载信息获取它。
func (d *Docker) imageSource(ctx context.Context, file string) (string, error) {
	if _, err := os.Stat(filepath.Join(d.images, file)); err != nil {
		return "", fmt.Errorf("未找到磁盘镜像 %s", file)
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		name, _ := os.Hostname()
		var self struct {
			Mounts []struct{ Source, Destination string }
		}
		if err := d.api(ctx, "GET", "/containers/"+name+"/json", nil, &self); err != nil {
			return "", err
		}
		for _, mount := range self.Mounts {
			if mount.Destination == d.images {
				return filepath.Join(mount.Source, file), nil
			}
		}
		return "", errors.New("运行端未挂载虚拟机镜像目录")
	}
	return filepath.Abs(filepath.Join(d.images, file))
}

func (d *Docker) Create(ctx context.Context, env string, s Spec) (string, error) {
	return d.createFrom(ctx, env, s, "")
}

func (d *Docker) createFrom(ctx context.Context, env string, s Spec, saved string) (string, error) {
	network := "devhub-" + env
	host := map[string]any{"NetworkMode": network, "NanoCpus": int64(s.CPU) * 1e9, "Memory": int64(s.Memory) << 20}
	cfg := map[string]any{
		"Image": s.Image, "Hostname": s.Role, "HostConfig": host,
		"Labels":           map[string]string{envLabel: env, kindLabel: s.Kind, roleLabel: s.Role},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{network: map[string]any{"Aliases": []string{s.Role}}}},
	}
	if len(s.Publish) > 0 {
		exposed := map[string]struct{}{}
		bindings := map[string][]map[string]string{}
		for _, port := range s.Publish {
			key := strconv.Itoa(port) + "/tcp"
			exposed[key] = struct{}{}
			bindings[key] = []map[string]string{{"HostIp": "127.0.0.1", "HostPort": ""}}
		}
		cfg["ExposedPorts"], host["PortBindings"] = exposed, bindings
	}
	if s.Kind == "vm" {
		source, err := d.imageSource(ctx, s.Image)
		if err != nil {
			return "", err
		}
		cfg["Image"] = cmp.Or(saved, d.vm)
		cfg["Entrypoint"] = []string{"/devhub-vm"}
		args := []string{strconv.Itoa(s.CPU), strconv.Itoa(s.Memory), s.Firmware}
		for _, port := range s.Ports {
			args = append(args, strconv.Itoa(port))
		}
		cfg["Cmd"] = args
		cfg["StopTimeout"] = 60
		host["Binds"] = []string{source + ":/base.qcow2:ro"}
		if info, err := os.Stat(filepath.Join(d.images, s.Image+".state")); err == nil && info.IsDir() {
			if s.Firmware != "uefi" {
				return "", errors.New("自动制作的 Windows 镜像需要 UEFI 固件")
			}
			host["Binds"] = []string{source + ":/base.qcow2:ro", source + ".state:/base.qcow2.state:ro"}
		}
		host["Memory"] = int64(s.Memory+512) << 20
		s.accel = cmp.Or(s.accel, os.Getenv("DEVHUB_VM_ACCEL"), "kvm")
		vmDevice(host, cfg, s.accel)
	} else {
		if len(s.Env) > 0 {
			vars := make([]string, 0, len(s.Env))
			for _, k := range slices.Sorted(maps.Keys(s.Env)) {
				vars = append(vars, k+"="+s.Env[k])
			}
			cfg["Env"] = vars
		}
		if saved != "" {
			cfg["Image"] = saved
		} else if err := d.ensureImage(ctx, s.Image); err != nil {
			return "", err
		}
		if !s.Native {
			cfg["Entrypoint"] = []string{"/devhub-worker", "serve"}
			cfg["Cmd"] = slices.Clone(s.Command)
			if len(s.Command) == 0 {
				cfg["Cmd"] = []string{}
			}
			cfg["WorkingDir"] = "/workspace"
		} else if len(s.Command) > 0 {
			cfg["Cmd"] = s.Command
		}
	}
	if !s.Native {
		startPeriod := 90 * time.Second
		if s.Kind == "vm" && s.accel == "tcg" {
			// 软件模拟下 Windows 开机和正常关机都可能需要几分钟。
			startPeriod = 15 * time.Minute
			cfg["StopTimeout"] = 5 * 60
		} else if s.Kind == "vm" && s.OS == "windows" {
			startPeriod = 5 * time.Minute
		}
		cfg["Healthcheck"] = map[string]any{"Test": []string{"CMD", "/devhub-worker", "ping"}, "Interval": 10 * time.Second, "Timeout": 4 * time.Second, "Retries": 3, "StartPeriod": startPeriod}
	}
	var response struct{ ID string }
	if err := d.api(ctx, "POST", "/containers/create?name="+network+"-"+s.Role, cfg, &response); err != nil {
		return "", err
	}
	if saved == "" && s.Kind == "container" && !s.Native {
		worker, err := os.ReadFile(d.worker)
		if err != nil {
			return response.ID, fmt.Errorf("读取 Linux Worker 失败，%w", err)
		}
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: "devhub-worker", Mode: 0755, Size: int64(len(worker))}); err != nil {
			return response.ID, err
		}
		if _, err := tw.Write(worker); err != nil {
			return response.ID, err
		}
		if err := tw.Close(); err != nil {
			return response.ID, err
		}
		err = d.api(ctx, "PUT", "/containers/"+response.ID+"/archive?path=/", &buf, nil)
		return response.ID, err
	}
	return response.ID, nil
}

func (d *Docker) Action(ctx context.Context, id, op string) error {
	if op == "delete" {
		return d.api(ctx, "DELETE", "/containers/"+id+"?force=1&v=1", nil, nil)
	}
	return d.api(ctx, "POST", "/containers/"+id+"/"+op, nil, nil)
}

func (d *Docker) Logs(ctx context.Context, id string, tail int) (string, error) {
	var c struct{ Config struct{ Tty bool } }
	if err := d.api(ctx, "GET", "/containers/"+id+"/json", nil, &c); err != nil {
		return "", err
	}
	r, err := d.request(ctx, "GET", "/containers/"+id+"/logs?stdout=1&stderr=1&timestamps=1&tail="+strconv.Itoa(tail), nil)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var result strings.Builder
	// Docker 按行取日志，单行长度仍可能远超前端一次能显示的范围。
	const limit = 1 << 20
	if c.Config.Tty {
		_, err = io.Copy(&result, io.LimitReader(r, limit+1))
		if result.Len() > limit {
			return result.String()[:limit] + "\n… 日志过长，仅显示前 1 MiB", err
		}
		return result.String(), err
	}
	for {
		_, size, err := dockerFrame(r)
		if errors.Is(err, io.EOF) {
			return result.String(), nil
		}
		if err != nil {
			return "", err
		}
		free := int64(limit - result.Len())
		if _, err := io.CopyN(&result, r, min(size, free)); err != nil {
			return "", err
		}
		if size > free {
			return result.String() + "\n… 日志过长，仅显示前 1 MiB", nil
		}
	}
}

// 非终端模式下，Docker 日志和 exec 都用八字节帧头标明输出流和内容长度。
func dockerFrame(r io.Reader) (byte, int64, error) {
	var head [8]byte
	_, err := io.ReadFull(r, head[:])
	return head[0], int64(binary.BigEndian.Uint32(head[4:])), err
}

func (d *Docker) Request(ctx context.Context, id, op, path string, input io.Reader, out io.Writer) error {
	cmd := []string{"/devhub-worker", "call", op, path}
	if op == "console_input" || op == "console_frame" {
		cmd = []string{"/devhub-vm", op}
	}
	cfg := map[string]any{"Cmd": cmd, "AttachStdin": input != nil, "AttachStdout": true, "AttachStderr": true}
	var created struct{ ID string }
	if err := d.api(ctx, "POST", "/containers/"+id+"/exec", cfg, &created); err != nil {
		return err
	}
	execPath := "/exec/" + created.ID
	var stderr strings.Builder
	err := d.streamExec(ctx, execPath, input, out, &stderr)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	var result struct{ ExitCode int }
	if err := d.api(ctx, "GET", execPath+"/json", nil, &result); err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return errors.New(cmp.Or(strings.TrimSpace(stderr.String()), fmt.Sprintf("容器进程退出码 %d", result.ExitCode)))
	}
	return nil
}

// Docker 升级连接后用原始字节传入请求。只关闭写端，让 Worker 读到 EOF 后仍能返回文件或截图。
func (d *Docker) streamExec(ctx context.Context, path string, input io.Reader, stdout, stderr io.Writer) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", d.socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req, err := http.NewRequestWithContext(ctx, "POST", dockerAPI+path+"/start", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if err := req.Write(conn); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return dockerFailure(resp)
	}
	if input != nil {
		if _, err := io.Copy(conn, input); err != nil {
			return err
		}
		if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
			return err
		}
	}
	for {
		stream, size, err := dockerFrame(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		dst := stdout
		switch stream {
		case 2:
			dst = stderr
		case 3:
			message, err := io.ReadAll(io.LimitReader(reader, size))
			if err != nil {
				return err
			}
			return errors.New(strings.TrimSpace(string(message)))
		}
		if _, err := io.CopyN(dst, reader, size); err != nil {
			return err
		}
	}
}
