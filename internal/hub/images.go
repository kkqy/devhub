package hub

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"devhub/internal/winimage"
)

// 安装虚拟机只使用新盘，和日常环境的差分盘分开管理。
type imageRuntime interface {
	launch(context.Context, ImageJob, bool) (string, error)
	status(context.Context, ImageJob) (running, ready bool, err error)
	Request(context.Context, string, string, string, io.Reader, io.Writer) error
	powerOff(context.Context, ImageJob) error
	removeBuilder(context.Context, ImageJob) error
}

type BuildRequest struct {
	OS       string `json:"os,omitempty"`
	Firmware string `json:"firmware,omitempty"`
	Version  string `json:"version,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Name     string `json:"name"`
	ISO      string `json:"iso"`
	Source   string `json:"source,omitempty"`
	Language string `json:"language"`
	Index    int    `json:"index"`
	CPU      int    `json:"cpu"`
	Memory   int    `json:"memory"`
	Size     int    `json:"size"`
	Review   bool   `json:"review"`
	Activate bool   `json:"activate,omitempty"`
	Accepted bool   `json:"accepted"`
}

type ImageJob struct {
	BuildRequest
	Accel     string    `json:"accel,omitempty"`
	ID        string    `json:"id"`
	Created   time.Time `json:"created"`
	Stage     string    `json:"stage"`
	Problem   string    `json:"problem,omitempty"`
	Container string    `json:"container,omitempty"`
	Received  int64     `json:"received,omitempty"`
	Total     int64     `json:"total,omitempty"`
}

type ImageFile struct {
	Version  string    `json:"version,omitempty"`
	Parent   string    `json:"parent,omitempty"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Refs     []string  `json:"refs,omitempty"`
	Job      string    `json:"job,omitempty"`
	OS       string    `json:"os,omitempty"`
	Firmware string    `json:"firmware,omitempty"`
}
type ImageList struct {
	Accel   string            `json:"accel"`
	Sources []winimage.Source `json:"sources"`
	Disks   []ImageFile       `json:"disks"`
	Media   []ImageFile       `json:"media"`
	Jobs    []ImageJob        `json:"jobs"`
	Error   string            `json:"error,omitempty"`
}

type imageProcess struct {
	cancel          context.CancelFunc
	done            chan struct{}
	save            chan struct{}
	screen          sync.Mutex
	received, total int64
}

type imageLibrary struct {
	h           *Hub
	dir, worker string
	runtime     imageRuntime
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	active      map[string]*imageProcess
	interval    time.Duration
}

func (h *Hub) openImages(dir, worker string, runner imageRuntime) error {
	path, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return err
	}
	_, err = h.db.Exec(`CREATE TABLE IF NOT EXISTS image_jobs(id TEXT PRIMARY KEY,body TEXT NOT NULL,password TEXT NOT NULL);
 UPDATE image_jobs SET body=json_set(body,'$.stage','paused','$.problem','运行服务已重启，可以继续下载')
 WHERE json_extract(body,'$.stage')='downloading';
 UPDATE image_jobs SET body=json_set(body,'$.stage','failed','$.problem','制作准备被中断，请查看任务后重新制作')
 WHERE json_extract(body,'$.stage') IN ('preparing','booting','publishing','exporting');`)
	if err != nil {
		return err
	}
	jobs, err := readRows[ImageJob](h.db, "SELECT body FROM image_jobs")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &imageLibrary{h: h, dir: path, worker: worker, runtime: runner, ctx: ctx, cancel: cancel, active: map[string]*imageProcess{}, interval: 5 * time.Second}
	h.images = l
	for _, j := range jobs {
		switch j.Stage {
		case "installing", "stopping", "verifying", "saving", "review":
			l.launchJob(j)
		}
	}
	return nil
}

func isoName(name string) bool {
	return len(name) > 4 && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\\`) && strings.HasSuffix(strings.ToLower(name), ".iso")
}

func (l *imageLibrary) directory(id string) string { return filepath.Join(l.dir, "."+id) }

// 在登记环境之前检查所有基盘，避免先创建同一任务里的容器，再发现缺少系统盘。
func (h *Hub) resolveDisk(s *Spec) error {
	if s.Kind != "vm" {
		return nil
	}
	if h.images != nil {
		path := filepath.Join(h.images.dir, s.Image)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("未找到基盘 %s，请先在镜像中心制作或导入基盘，再重新申请环境", s.Image)
		}
		var system, firmware string
		err = h.db.QueryRow(`SELECT coalesce(json_extract(body,'$.os'),''),coalesce(json_extract(body,'$.firmware'),'') FROM image_jobs WHERE json_extract(body,'$.name')=? AND json_extract(body,'$.stage')='ready'`, s.Image).Scan(&system, &firmware)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if system != "" && system != s.OS {
			return fmt.Errorf("基盘 %s 需要选择 %s", s.Image, system)
		}
		if firmware != "" {
			s.Firmware = cmp.Or(s.Firmware, firmware)
			if s.Firmware != firmware {
				return fmt.Errorf("基盘 %s 需要 %s 固件", s.Image, firmware)
			}
		}
		if state, err := os.Stat(path + ".state"); err == nil && state.IsDir() {
			s.Firmware = cmp.Or(s.Firmware, "uefi")
			if s.Firmware != "uefi" || s.OS != "windows" {
				return fmt.Errorf("基盘 %s 需选择 Windows 系统和 UEFI 固件", s.Image)
			}
		}
	}
	s.Firmware = cmp.Or(s.Firmware, "bios")
	return nil
}

func (l *imageLibrary) list() (ImageList, error) {
	view := ImageList{Accel: l.h.acceleration(localNode), Sources: winimage.Sources, Disks: []ImageFile{}, Media: []ImageFile{}, Jobs: []ImageJob{}}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return view, err
	}
	envs, err := readRows[Environment](l.h.db, "SELECT body FROM environments")
	if err != nil {
		return view, err
	}
	refs := map[string][]string{}
	for _, e := range envs {
		if e.Node != "" && e.Node != localNode && e.Phase != "queued" {
			continue
		}
		for _, m := range e.Machines {
			if m.Kind == "vm" {
				refs[m.Image] = append(refs[m.Image], e.Name+" · "+m.Role)
			}
		}
	}
	saved, err := readRows[Snapshot](l.h.db, "SELECT body FROM snapshots")
	if err != nil {
		return view, err
	}
	for _, s := range saved {
		if s.Node != localNode {
			continue
		}
		for _, spec := range s.Machines {
			if spec.Kind == "vm" {
				refs[spec.Image] = append(refs[spec.Image], "快照 · "+s.Name)
			}
		}
	}
	jobs, err := readRows[ImageJob](l.h.db, "SELECT body FROM image_jobs ORDER BY rowid DESC")
	if err != nil {
		return view, err
	}
	owners := map[string]ImageJob{}
	l.mu.Lock()
	for _, j := range jobs {
		if j.Stage == "ready" {
			owners[j.Name] = j
			continue
		}
		if p := l.active[j.ID]; p != nil {
			j.Received, j.Total = p.received, p.total
		}
		if j.Stage == "paused" {
			if s, err := winimage.Lookup(j.Source); err == nil {
				if f, err := os.Stat(winimage.PartPath(l.dir, s)); err == nil {
					j.Received = f.Size()
				}
			}
		}
		source := cmp.Or(j.Parent, j.ISO)
		refs[source] = append(refs[source], cmp.Or(j.Name, "微软下载"))
		if j.Stage == "publishing" {
			refs[j.Name] = append(refs[j.Name], "正在保存基盘")
		}
		view.Jobs = append(view.Jobs, j)
	}
	l.mu.Unlock()
	for _, file := range entries {
		name := file.Name()
		if !file.Type().IsRegular() || (!diskName.MatchString(name) && !isoName(name)) {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		item := ImageFile{Name: name, Size: info.Size(), Modified: info.ModTime(), Refs: refs[name], Job: owners[name].ID}
		if item.Job != "" {
			j := owners[name]
			item.OS, item.Firmware = cmp.Or(j.OS, "windows"), cmp.Or(j.Firmware, "uefi")
			item.Version, item.Parent = j.Version, j.Parent
		}
		if isoName(name) {
			view.Media = append(view.Media, item)
		} else {
			view.Disks = append(view.Disks, item)
		}
	}
	return view, nil
}

func (l *imageLibrary) upload(name string, data io.Reader) error {
	if !isoName(name) {
		return errors.New("请上传 .iso 安装介质")
	}
	tmp, err := os.CreateTemp(l.dir, ".upload-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := winimage.CheckISO(tmp.Name()); err != nil {
		return err
	}
	l.h.change.Lock()
	defer l.h.change.Unlock()
	list, err := l.list()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list.Jobs, func(j ImageJob) bool { return j.ISO == name }) {
		return errors.New("安装介质名称已被任务占用")
	}
	return winimage.Publish(tmp.Name(), filepath.Join(l.dir, name))
}

func (l *imageLibrary) removeFile(name string) error {
	l.h.change.Lock()
	defer l.h.change.Unlock()
	list, err := l.list()
	if err != nil {
		return err
	}
	for _, file := range slices.Concat(list.Disks, list.Media) {
		if file.Name != name {
			continue
		}
		if len(file.Refs) > 0 {
			return fmt.Errorf("文件仍被使用，%s", strings.Join(file.Refs, "，"))
		}
		path := filepath.Join(l.dir, name)
		if err := os.Remove(path); err != nil {
			return err
		}
		if file.Job != "" {
			if err := os.RemoveAll(path + ".state"); err != nil {
				return err
			}
			_, err = l.h.db.Exec("DELETE FROM image_jobs WHERE id=?", file.Job)
			if err != nil {
				return err
			}
		}
		l.h.record(Event{Name: name, At: time.Now(), Source: "Web", Action: "删除镜像文件"})
		return nil
	}
	return errors.New("镜像文件不存在")
}

func (l *imageLibrary) get(id string) (ImageJob, error) {
	var body string
	var j ImageJob
	err := l.h.db.QueryRow("SELECT body FROM image_jobs WHERE id=?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return j, errors.New("未找到制作任务")
	}
	if err != nil {
		return j, err
	}
	err = json.Unmarshal([]byte(body), &j)
	return j, err
}

func (l *imageLibrary) password(id string) (string, error) {
	var password string
	err := l.h.db.QueryRow("SELECT password FROM image_jobs WHERE id=?", id).Scan(&password)
	if err != nil || password == "" {
		return "", errors.New("此镜像没有可查看的测试账号")
	}
	return password, nil
}

func (l *imageLibrary) create(in BuildRequest, downloadOnly bool) (ImageJob, error) {
	var j ImageJob
	if in.OS != "" && in.OS != "linux" && in.OS != "windows" {
		return j, errors.New("不支持的基盘操作系统")
	}
	if in.OS == "linux" && !downloadOnly {
		return l.createLinux(in)
	}
	in.OS, in.Firmware, in.Parent = "windows", "uefi", ""
	if in.Activate && (in.Source == "" || downloadOnly) {
		return j, errors.New("仅制作微软官方评估版基盘时可选择联网激活")
	}
	if in.Source != "" {
		src, err := winimage.Lookup(in.Source)
		if err != nil {
			return j, err
		}
		in.ISO, in.Language, in.Index = src.ID+".iso", src.Language, 1
	}
	if !isoName(in.ISO) {
		return j, errors.New("请选择 Windows ISO")
	}
	password := ""
	if downloadOnly {
		if in.Source == "" {
			return j, errors.New("请选择下载版本")
		}
		in.Name = ""
	} else {
		if !in.Accepted {
			return j, errors.New("请确认适用的 Windows 许可条款后再安装")
		}
		if !diskName.MatchString(in.Name) {
			return j, errors.New("基盘名称须为字母或数字开头的 .qcow2 文件名")
		}
		in.CPU, in.Memory, in.Size, in.Index = cmp.Or(in.CPU, 4), cmp.Or(in.Memory, 8192), cmp.Or(in.Size, 96), cmp.Or(in.Index, 1)
		if in.Index < 1 || in.CPU < 2 || in.Memory < 4096 || in.Size < 64 {
			return j, errors.New("请使用有效的版本索引，至少分配 2 核、4096 MiB 内存和 64 GiB 磁盘")
		}
		if err := checkLimits(in.CPU, in.Memory); err != nil {
			return j, err
		}
		if in.Language != "zh-CN" && in.Language != "en-US" {
			return j, errors.New("请选择与安装介质一致的语言")
		}
		password = winimage.Password()
	}
	l.h.change.Lock()
	defer l.h.change.Unlock()
	view, err := l.list()
	if err != nil {
		return j, err
	}
	for _, active := range view.Jobs {
		if in.Name != "" && active.Name == in.Name {
			return j, errors.New("已有同名制作任务")
		}
		if active.ISO == in.ISO && (active.Stage == "downloading" || active.Stage == "paused") {
			return j, errors.New("该介质正在下载，请在已有任务中继续")
		}
	}
	if in.Name != "" && slices.ContainsFunc(view.Disks, func(f ImageFile) bool { return f.Name == in.Name }) {
		return j, errors.New("基盘已存在，请使用新文件名")
	}
	stage := "preparing"
	if !slices.ContainsFunc(view.Media, func(f ImageFile) bool { return f.Name == in.ISO }) {
		if in.Source == "" {
			return j, errors.New("所选 ISO 文件不存在")
		}
		stage = "downloading"
	} else if downloadOnly {
		return j, errors.New("该版本已经下载，可以直接制作镜像")
	}
	j = ImageJob{BuildRequest: in, ID: "build-" + strings.ToLower(rand.Text()[:12]), Created: time.Now(), Stage: stage}
	if j.Stage == "preparing" {
		if err := l.admit(l.ctx, &j); err != nil {
			return j, err
		}
	}
	body, _ := json.Marshal(j)
	if _, err := l.h.db.Exec("INSERT INTO image_jobs VALUES (?,?,?)", j.ID, string(body), password); err != nil {
		return j, err
	}
	if j.Stage != "waiting" {
		l.launchJob(j)
	}
	return j, nil
}
