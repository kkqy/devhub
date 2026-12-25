// 每台虚拟机独占一个容器。磁盘改动和固件变量均保存在其可写层中。
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) < 4 {
		log.Fatal("请指定 CPU 核心数、内存 MiB 和固件类型")
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3], os.Args[4:]); err != nil {
		log.Fatal(err)
	}
}

func run(cpu, memory, firmware string, ports []string) error {
	if _, err := os.Stat("disk.qcow2"); errors.Is(err, os.ErrNotExist) {
		initDisk := exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", "/base.qcow2", "disk.qcow2")
		initDisk.Stdout, initDisk.Stderr = os.Stdout, os.Stderr
		if err := initDisk.Run(); err != nil {
			return err
		}
	}
	// 只有应用端口在任务网络内可见。Worker 由承载容器通过回环地址访问。
	network := "user,id=lan,hostfwd=tcp:127.0.0.1:17671-:17671"
	for _, port := range ports {
		network += ",hostfwd=tcp::" + port + "-:" + port
	}
	args := []string{"-nodefaults", "-machine", "q35,accel=kvm", "-cpu", "host", "-smp", cpu, "-m", memory,
		"-display", "none", "-device", "VGA", "-qmp", "stdio",
		"-drive", "file=disk.qcow2,format=qcow2,if=none,id=os", "-device", "ide-hd,drive=os,bus=ide.0",
		"-netdev", network, "-device", "e1000e,netdev=lan"}
	if firmware == "uefi" {
		if _, err := os.Stat("vars.fd"); errors.Is(err, os.ErrNotExist) {
			vars, err := os.ReadFile("/usr/share/OVMF/OVMF_VARS_4M.fd")
			if err != nil {
				return err
			}
			if err := os.WriteFile("vars.fd", vars, 0600); err != nil {
				return err
			}
		}
		args = append(args, "-drive", "if=pflash,format=raw,unit=0,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd", "-drive", "if=pflash,format=raw,unit=1,file=vars.fd")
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
	select {
	case err := <-done:
		return err
	case <-signals:
		// 由来宾系统处理电源键。Docker 按实例停止期限管理最后的退出。
		fmt.Fprintln(monitor, `{"execute":"system_powerdown"}`)
		return <-done
	}
}
