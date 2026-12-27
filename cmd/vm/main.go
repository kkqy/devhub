// 每台虚拟机独占一个容器。任务使用差分盘，制作程序只在新建的空白盘上安装系统。
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"devhub/internal/winimage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(params []string) error {
	if len(params) == 1 {
		switch params[0] {
		case "console_frame":
			frame, err := winimage.Frame(context.Background(), ".")
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(frame)
			return err
		case "console_input":
			var event winimage.Input
			if err := json.NewDecoder(os.Stdin).Decode(&event); err != nil {
				return err
			}
			return winimage.Send(context.Background(), ".", event)
		}
	}
	if len(params) < 3 {
		return errors.New("请指定 CPU 核心数、内存 MiB 和固件类型")
	}
	linuxSeed := params[0] == "linux-init"
	if linuxSeed || params[0] == "linux-verify" {
		if len(params) != 4 {
			return errors.New("请提供 Linux 制作机配置")
		}
		params = params[1:]
	}
	install, verify := params[0] == "install", params[0] == "verify"
	cpu, memory, firmware := params[0], params[1], params[2]
	ports := params[3:]
	base := cmp.Or(os.Getenv("DEVHUB_BASE"), "/base.qcow2")
	_, diskErr := os.Stat("disk.qcow2")
	fresh := errors.Is(diskErr, os.ErrNotExist)
	var disk *exec.Cmd
	if install || verify {
		cpu, memory, firmware = params[1], params[2], "uefi"
		ports = nil
		if install {
			if len(params) != 4 {
				return errors.New("请指定磁盘大小")
			}
			if !fresh {
				return errors.New("安装任务需要新的空白磁盘")
			}
			disk = exec.Command("qemu-img", "create", "-f", "qcow2", "disk.qcow2", params[3]+"G")
		}
	} else if fresh {
		disk = exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, "disk.qcow2")
	}
	if disk != nil {
		disk.Stdout, disk.Stderr = os.Stdout, os.Stderr
		if err := disk.Run(); err != nil {
			return err
		}
	}

	// 只有应用端口在任务网络内可见。Worker 由承载容器通过回环地址访问。
	network := "user,id=lan,hostfwd=tcp:127.0.0.1:17671-:17671"
	if install || linuxSeed {
		// 首次配置时离线，保留显式转发的 Worker 端口。验证和预装使用正常网络。
		network += ",restrict=on"
	}
	for _, port := range ports {
		network += ",hostfwd=tcp::" + port + "-:" + port
	}
	accel, model := "kvm", "host"
	if os.Getenv("DEVHUB_VM_ACCEL") == "tcg" {
		accel, model = "tcg", "max"
	}
	_, presetErr := os.Stat(base + ".state")
	secure := install || verify || presetErr == nil
	machine := "q35,accel=" + accel
	if secure {
		machine += ",smm=on"
	}
	args := []string{
		"-nodefaults", "-machine", machine, "-cpu", model, "-smp", cpu, "-m", memory,
		"-display", "none", "-device", "VGA", "-qmp", "stdio",
		"-drive", "file=disk.qcow2,format=qcow2,if=none,id=os", "-device", "ide-hd,drive=os,bus=ide.0,bootindex=1",
		"-netdev", network, "-device", "e1000e,netdev=lan",
	}
	args = append(args, "-qmp", "unix:console.sock,server=on,wait=off")
	if !secure {
		args = append(args, "-device", "qemu-xhci,id=xhci", "-device", "usb-tablet,bus=xhci.0")
	}
	if install {
		args = append(args,
			"-drive", "file=install.iso,media=cdrom,readonly=on,format=raw,if=none,id=win", "-device", "ide-cd,drive=win,bus=ide.1,bootindex=2",
			"-drive", "file=answer.iso,media=cdrom,readonly=on,format=raw,if=none,id=seed", "-device", "ide-cd,drive=seed,bus=ide.2")
	}
	if linuxSeed {
		args = append(args, "-drive", "file=answer.iso,media=cdrom,readonly=on,format=raw,if=none,id=seed", "-device", "ide-cd,drive=seed,bus=ide.1")
	}
	if firmware == "uefi" {
		ovmf := cmp.Or(os.Getenv("DEVHUB_OVMF"), "/usr/share/OVMF")
		code, template, vars := "OVMF_CODE_4M.fd", "OVMF_VARS_4M.fd", "vars.fd"
		if secure {
			code, template, vars = "OVMF_CODE_4M.ms.fd", "OVMF_VARS_4M.ms.fd", "firmware/vars.fd"
			if fresh && !install && presetErr == nil {
				if err := os.CopyFS("firmware", os.DirFS(base+".state")); err != nil {
					return err
				}
			}
			if err := os.MkdirAll("firmware/tpm", 0700); err != nil {
				return err
			}
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			tpm := exec.Command("swtpm", "socket", "--tpm2", "--terminate", "--daemon",
				"--tpmstate", "dir="+filepath.Join(dir, "firmware", "tpm"), "--ctrl", "type=unixio,path="+filepath.Join(dir, "tpm.sock"))
			if out, err := tpm.CombinedOutput(); err != nil {
				return fmt.Errorf("启动虚拟 TPM 失败，%w %s", err, out)
			}
			args = append(args,
				"-global", "driver=cfi.pflash01,property=secure,value=on",
				"-chardev", "socket,id=chrtpm,path=tpm.sock", "-tpmdev", "emulator,id=tpm0,chardev=chrtpm", "-device", "tpm-tis,tpmdev=tpm0",
				"-device", "qemu-xhci,id=xhci", "-device", "usb-tablet,bus=xhci.0", "-rtc", "base=localtime")
		}
		if _, err := os.Stat(vars); errors.Is(err, os.ErrNotExist) {
			initial, err := os.ReadFile(filepath.Join(ovmf, template))
			if err != nil {
				return err
			}
			if err := os.WriteFile(vars, initial, 0600); err != nil {
				return err
			}
		}
		args = append(args, "-drive", "if=pflash,format=raw,unit=0,readonly=on,file="+filepath.Join(ovmf, code),
			"-drive", "if=pflash,format=raw,unit=1,file="+vars)
	}
	cmd := exec.Command("qemu-system-x86_64", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	monitor, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Fprintln(monitor, `{"execute":"qmp_capabilities"}`)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	// 仅首次从安装光盘引导时响应“按任意键”，磁盘启动和重启均不发送按键。
	var boot <-chan time.Time
	until := time.Now().Add(12 * time.Second)
	if install {
		boot = time.Tick(time.Second)
		if accel == "tcg" {
			until = time.Now().Add(28 * time.Second)
		}
	}
	for {
		select {
		case err := <-done:
			return err
		case <-boot:
			if time.Now().After(until) {
				boot = nil
				continue
			}
			fmt.Fprintln(monitor, `{"execute":"send-key","arguments":{"keys":[{"type":"qcode","data":"spc"}]}}`)
		case <-signals:
			fmt.Fprintln(monitor, `{"execute":"system_powerdown"}`)
			return <-done
		}
	}
}
