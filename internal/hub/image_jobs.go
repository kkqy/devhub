package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"devhub/internal/winimage"
)

func (l *imageLibrary) persist(j *ImageJob, stage string) error {
	j.Stage = stage
	body, err := json.Marshal(j)
	if err != nil {
		return err
	}
	_, err = l.h.db.Exec("UPDATE image_jobs SET body=? WHERE id=?", string(body), j.ID)
	return err
}

func (l *imageLibrary) launchJob(j ImageJob) {
	ctx, cancel := context.WithCancel(l.ctx)
	p := &imageProcess{cancel: cancel, done: make(chan struct{}), save: make(chan struct{}, 1)}
	l.mu.Lock()
	l.active[j.ID] = p
	l.mu.Unlock()
	l.h.jobs.Go(func() {
		defer func() {
			cancel()
			l.mu.Lock()
			delete(l.active, j.ID)
			close(p.done)
			l.mu.Unlock()
		}()
		err := l.runJob(ctx, &j, p)
		if err == nil {
			return
		}
		stage := "failed"
		j.Problem = err.Error()
		if j.Stage == "downloading" {
			stage = "paused"
			j.Total = p.total
			if ctx.Err() != nil {
				j.Problem = ""
			}
		} else if ctx.Err() != nil && j.Stage != "preparing" && j.Stage != "booting" {
			return
		}
		if err := l.persist(&j, stage); err != nil {
			log.Println("保存制作进度失败", err)
		}
		if stage == "failed" {
			l.h.record(Event{At: time.Now(), Name: j.Name, Source: "Web", Action: "制作基盘", Error: j.Problem})
		}
	})
}

// 离线安装后从系统盘联网启动。若要预装软件，先交给用户操作，再冷启动验证一次。
func (l *imageLibrary) runJob(ctx context.Context, j *ImageJob, p *imageProcess) error {
	work := l.directory(j.ID)
	if j.Stage == "downloading" {
		src, err := winimage.Lookup(j.Source)
		if err != nil {
			return err
		}
		if err = winimage.Download(ctx, l.dir, src, func(received, total int64) {
			l.mu.Lock()
			p.received, p.total = received, total
			l.mu.Unlock()
		}); err != nil {
			return err
		}
		l.h.record(Event{At: time.Now(), Name: j.ISO, Source: "Web", Action: "下载微软 ISO"})
		if j.Name == "" {
			_, err = l.h.db.Exec("DELETE FROM image_jobs WHERE id=?", j.ID)
			return err
		}
		return l.persist(j, "waiting")
	}
	if j.Stage == "preparing" {
		if err := os.Mkdir(work, 0700); err != nil {
			return err
		}
		if j.OS == "linux" {
			if err := l.seedLinux(ctx, *j); err != nil {
				return err
			}
		} else {
			if err := winimage.CheckISO(filepath.Join(l.dir, j.ISO)); err != nil {
				return err
			}
			password, err := l.password(j.ID)
			if err != nil {
				return err
			}
			setup := winimage.Setup{Language: j.Language, Index: j.Index, Password: password, Activate: j.Activate}
			if err = winimage.Seed(ctx, work, l.worker, setup); err != nil {
				return err
			}
		}
		var err error
		// 容器创建后先记录 ID，放弃任务时才能连同临时磁盘一起移除。
		j.Accel = l.h.acceleration(localNode)
		j.Container, err = l.runtime.launch(context.WithoutCancel(ctx), *j, false)
		if err != nil {
			return err
		}
		if err := l.persist(j, "installing"); err != nil {
			return err
		}
	}
	tick := time.NewTicker(l.interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.save:
			if j.Stage == "review" {
				if err := l.runtime.powerOff(ctx, *j); err != nil {
					return err
				}
				j.Review = false
				j.Problem = ""
				if err := l.persist(j, "stopping"); err != nil {
					return err
				}
			}
			continue
		case <-tick.C:
		}
		running, ready, err := l.runtime.status(ctx, *j)
		if err != nil {
			return err
		}
		switch j.Stage {
		case "installing", "verifying", "review":
			if !running {
				return errors.New("虚拟机在验证前退出，请查看运行日志")
			}
			if j.Stage == "review" || !ready {
				continue
			}
			next := "stopping"
			if j.Stage == "verifying" {
				next = "saving"
				if j.Activate {
					err := l.waitForActivation(ctx, j.Container, j.Accel)
					if ctx.Err() != nil {
						return ctx.Err()
					}
					j.Activate = false
					if err != nil {
						j.Problem = "未能确认评估版已激活，请进入联网桌面的「设置 → 系统 → 激活」处理后再保存。"
						j.Review = true
					}
					l.h.record(Event{At: time.Now(), Name: j.Name, Source: "Web", Action: "联网激活 Windows 评估版", Error: j.Problem})
				}
				if j.Review {
					next = "review"
				}
			}
			if next != "review" {
				if err := l.runtime.powerOff(ctx, *j); err != nil {
					return err
				}
			}
			if err := l.persist(j, next); err != nil {
				return err
			}
		case "stopping", "saving":
			if running {
				continue
			}
			if err := l.runtime.removeBuilder(ctx, *j); err != nil {
				return err
			}
			j.Container = ""
			if j.Stage == "saving" {
				return l.publish(j)
			}
			if err := l.persist(j, "booting"); err != nil {
				return err
			}
			if err := os.Remove(filepath.Join(work, "answer.iso")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			j.Accel = l.h.acceleration(localNode)
			j.Container, err = l.runtime.launch(context.WithoutCancel(ctx), *j, true)
			if err != nil {
				return err
			}
			if err := l.persist(j, "verifying"); err != nil {
				return err
			}
		}
	}
}

// 一次性任务在联网登录时执行，Worker 能响应时 Windows 可能还在联系微软。
func (l *imageLibrary) waitForActivation(ctx context.Context, id, accel string) error {
	timeoutSeconds := 10 * 60
	if accel == "tcg" || (accel == "" && l.h.acceleration(localNode) == "tcg") {
		timeoutSeconds = 30 * 60
	}
	wait := strings.NewReader(fmt.Sprintf(`{"path":"C:\\DevHub\\activation.txt","contains":"done-","timeout_seconds":%d}`, timeoutSeconds))
	if err := l.runtime.Request(ctx, id, "log_wait", "", wait, io.Discard); err != nil {
		return err
	}
	var result strings.Builder
	if err := l.runtime.Request(ctx, id, "download", `C:\DevHub\activation.txt`, nil, &result); err != nil {
		return err
	}
	if strings.TrimSpace(result.String()) != "done-activated" {
		return errors.New("评估版尚未激活")
	}
	return nil
}

func (l *imageLibrary) publish(j *ImageJob) error {
	if err := l.persist(j, "publishing"); err != nil {
		return err
	}
	work, target := l.directory(j.ID), filepath.Join(l.dir, j.Name)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("同名基盘已存在")
	}
	if _, err := os.Lstat(target + ".state"); !errors.Is(err, os.ErrNotExist) {
		return errors.New("同名固件目录已存在")
	}
	_, firmwareErr := os.Stat(filepath.Join(work, "firmware"))
	if firmwareErr == nil {
		if err := os.Rename(filepath.Join(work, "firmware"), target+".state"); err != nil {
			return err
		}
	} else if j.OS != "linux" && j.Parent == "" {
		return firmwareErr
	}
	if err := winimage.Publish(filepath.Join(work, "disk.qcow2"), target); err != nil {
		if firmwareErr == nil {
			_ = os.Rename(target+".state", filepath.Join(work, "firmware"))
		}
		return err
	}
	if err := l.persist(j, "ready"); err != nil {
		return err
	}
	l.h.record(Event{At: time.Now(), Name: j.Name, Source: "Web", Action: "保存虚拟机基盘"})
	if err := os.RemoveAll(work); err != nil {
		log.Println("清理已保存基盘的制作目录失败", err)
	}
	return nil
}

func (l *imageLibrary) action(ctx context.Context, id, action string) error {
	l.h.change.Lock()
	defer l.h.change.Unlock()
	j, err := l.get(id)
	if err != nil {
		return err
	}
	l.mu.Lock()
	p := l.active[id]
	l.mu.Unlock()
	switch action {
	case "save":
		if j.Stage != "review" || p == nil {
			return errors.New("请在桌面准备完成后再保存")
		}
		select {
		case p.save <- struct{}{}:
		default:
		}
		return nil
	case "resume":
		if j.Stage != "paused" || p != nil {
			return errors.New("该任务未暂停")
		}
		j.Problem = ""
		j.Total = 0
		if err := l.persist(&j, "downloading"); err != nil {
			return err
		}
		l.launchJob(j)
		return nil
	case "pause":
		if j.Stage != "downloading" || p == nil {
			return errors.New("当前没有正在下载的文件")
		}
		p.cancel()
		<-p.done
		return nil
	case "discard":
		if j.Stage == "ready" || j.Stage == "publishing" || j.Stage == "exporting" {
			return errors.New("请从基盘列表管理已发布的镜像")
		}
		if p != nil {
			p.cancel()
			<-p.done
			j, err = l.get(id)
			if err != nil {
				return err
			}
			if j.Stage == "ready" {
				return errors.New("基盘已经保存")
			}
		}
		if j.Container != "" {
			if err := l.runtime.removeBuilder(ctx, j); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(l.directory(j.ID)); err != nil {
			return err
		}
		if j.Stage == "paused" {
			src, err := winimage.Lookup(j.Source)
			if err != nil {
				return err
			}
			part := winimage.PartPath(l.dir, src)
			for _, path := range []string{part, part + ".validator"} {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
		_, err = l.h.db.Exec("DELETE FROM image_jobs WHERE id=?", id)
		if err == nil {
			l.h.record(Event{At: time.Now(), Name: j.ISO, Source: "Web", Action: "放弃制作任务"})
		}
		return err
	default:
		return fmt.Errorf("不支持的制作操作 %q", action)
	}
}

func (l *imageLibrary) console(ctx context.Context, id string, in *winimage.Input) ([]byte, error) {
	l.mu.Lock()
	p := l.active[id]
	l.mu.Unlock()
	if p == nil {
		return nil, errors.New("该制作任务没有运行中的虚拟机")
	}
	p.screen.Lock()
	defer p.screen.Unlock()
	if in != nil {
		return nil, winimage.Send(ctx, l.directory(id), *in)
	}
	return winimage.Frame(ctx, l.directory(id))
}
