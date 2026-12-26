package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Spec 表示模板中的一个角色。内存单位为 MiB，CPU 单位为核。
type Spec struct {
	Role     string   `json:"role" yaml:"role"`
	Kind     string   `json:"kind" yaml:"kind"`
	Image    string   `json:"image" yaml:"image"`
	OS       string   `json:"os,omitempty" yaml:"os"`
	CPU      int      `json:"cpu" yaml:"cpu"`
	Memory   int      `json:"memory" yaml:"memory"`
	Command  []string `json:"command,omitempty" yaml:"command"`
	Native   bool     `json:"native,omitzero" yaml:"native"`
	Firmware string   `json:"firmware,omitempty" yaml:"firmware"`
	Ports    []int    `json:"ports,omitempty" yaml:"ports" jsonschema:"虚拟机内供同任务其他机器访问的 TCP 端口，如 [9001]"`
}

type Template struct {
	ID          string `json:"id" yaml:"id"`
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
	Machines    []Spec `json:"machines" yaml:"machines"`
}

type Allocation struct {
	Spec
	ID string `json:"id,omitempty"`
}

type Environment struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Template string       `json:"template"`
	Created  time.Time    `json:"created"`
	Phase    string       `json:"phase"`
	Problem  string       `json:"problem,omitempty"`
	Network  string       `json:"network"`
	Machines []Allocation `json:"machines"`
}

type Instance struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Role        string    `json:"role,omitempty"`
	Environment string    `json:"environment,omitempty"`
	Image       string    `json:"image"`
	OS          string    `json:"os,omitempty"`
	State       string    `json:"state"`
	Health      string    `json:"health,omitempty"`
	Status      string    `json:"status"`
	Created     time.Time `json:"created"`
	IP          string    `json:"ip"`
	Network     string    `json:"network"`
	Ports       []string  `json:"ports,omitempty"`
	Managed     bool      `json:"managed"`
	Worker      bool      `json:"worker"`
	Cores       int       `json:"cores,omitzero"`
	Sample
}

type Sample struct {
	CPU    *float64 `json:"cpu"`
	Memory uint64   `json:"memory"`
	Limit  uint64   `json:"limit"`
	RX     uint64   `json:"rx"`
	TX     uint64   `json:"tx"`
}

type Host struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Platform string   `json:"platform"`
	Cores    int      `json:"cores"`
	KVM      bool     `json:"kvm"`
	CPU      *float64 `json:"cpu"`
	Memory   uint64   `json:"memory"`
	Total    uint64   `json:"total"`
	Disk     uint64   `json:"disk"`
	Capacity uint64   `json:"capacity"`
}
type Point struct {
	At     time.Time `json:"at"`
	CPU    *float64  `json:"cpu"`
	Memory float64   `json:"memory"`
}
type Event struct {
	At     time.Time `json:"at"`
	Name   string    `json:"name"`
	Action string    `json:"action"`
	Source string    `json:"source"`
	Error  string    `json:"error,omitempty"`
}
type State struct {
	Images       ImageList     `json:"images"`
	Demo         bool          `json:"demo"`
	Auth         bool          `json:"auth"`
	Error        string        `json:"error,omitempty"`
	Updated      time.Time     `json:"updated"`
	Host         Host          `json:"host"`
	Machines     []Instance    `json:"machines"`
	Environments []Environment `json:"environments"`
	History      []Point       `json:"history"`
	Events       []Event       `json:"events"`
	Templates    []Template    `json:"templates"`
}

// Engine 的所有写操作只接收管理器已经核对过的完整资源 ID。
type Engine interface {
	List(context.Context) ([]Instance, error)
	Metrics(context.Context, []Instance) (Host, error)
	Network(context.Context, string) (string, error)
	RemoveNetwork(context.Context, string, string) error
	Create(context.Context, string, Spec) (string, error)
	Action(context.Context, string, string) error
	Logs(context.Context, string, int) (string, error)
	Request(context.Context, string, string, string, io.Reader, io.Writer) error
}

var roleName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var diskName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*\.qcow2$`)

func (s *Spec) prepare() error {
	if !roleName.MatchString(s.Role) {
		return errors.New("角色名须以小写字母开头，只能使用小写字母、数字和连字符，最多 40 个字符")
	}
	s.Image = strings.TrimSpace(s.Image)
	if s.Image == "" {
		return errors.New("请填写镜像名")
	}
	switch s.Kind {
	case "container":
		if len(s.Ports) > 0 {
			return errors.New("容器可以直接通过角色名访问，无需填写虚拟机端口")
		}
		s.CPU = cmp.Or(s.CPU, 1)
		s.Memory = cmp.Or(s.Memory, 1024)
		s.OS = "linux"
	case "vm":
		if !diskName.MatchString(s.Image) {
			return errors.New("请填写镜像目录中的 .qcow2 文件名")
		}
		s.CPU = cmp.Or(s.CPU, 2)
		s.Memory = cmp.Or(s.Memory, 4096)
		s.OS = cmp.Or(s.OS, "windows")
		if !slices.Contains([]string{"", "bios", "uefi"}, s.Firmware) || !slices.Contains([]string{"linux", "windows"}, s.OS) {
			return errors.New("虚拟机需要选择 BIOS 或 UEFI，以及 Linux 或 Windows")
		}
		if s.Native || len(s.Command) > 0 {
			return errors.New("虚拟机通过磁盘启动，请移除容器启动参数")
		}
		for i, port := range s.Ports {
			if port < 1 || port > 65535 || port == 17671 {
				return errors.New("TCP 端口应在 1 到 65535 之间，17671 已用于 Worker")
			}
			if slices.Contains(s.Ports[:i], port) {
				return fmt.Errorf("重复的 TCP 端口 %d", port)
			}
		}
	default:
		return errors.New("请选择容器或虚拟机")
	}
	if s.CPU < 1 || s.Memory < 64 {
		return errors.New("至少分配 1 个 CPU 核心和 64 MiB 内存")
	}
	return nil
}

func LoadTemplates(dir string) ([]Template, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	templates := []Template{}
	for _, file := range paths {
		data, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		var tmpl Template
		dec := yaml.NewDecoder(data)
		dec.KnownFields(true)
		err = dec.Decode(&tmpl)
		data.Close()
		if err != nil {
			return nil, fmt.Errorf("读取模板 %s 失败，%w", file, err)
		}
		tmpl.ID = cmp.Or(tmpl.ID, strings.TrimSuffix(filepath.Base(file), ".yaml"))
		if slices.ContainsFunc(templates, func(t Template) bool { return t.ID == tmpl.ID }) {
			return nil, fmt.Errorf("模板 %s 重复", tmpl.ID)
		}
		if err := prepareSpecs(tmpl.Machines); err != nil {
			return nil, fmt.Errorf("模板 %s 无效，%w", tmpl.ID, err)
		}
		templates = append(templates, tmpl)
	}
	return templates, nil
}

func prepareSpecs(specs []Spec) error {
	if len(specs) == 0 {
		return errors.New("环境至少要有一台机器")
	}
	roles := map[string]bool{}
	for i := range specs {
		if err := specs[i].prepare(); err != nil {
			return err
		}
		if roles[specs[i].Role] {
			return fmt.Errorf("角色名 %s 已使用", specs[i].Role)
		}
		roles[specs[i].Role] = true
	}
	return nil
}
