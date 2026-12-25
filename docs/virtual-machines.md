# 准备 Windows 或 Linux 虚拟机

一套 `desktop` 环境包含一台 Linux 开发容器和一台 Windows 桌面虚拟机。DevHub 可按需创建和回收虚拟机，系统安装、许可和测试账号由镜像制作者负责。

## 1. 检查虚拟化主机

在 Linux x86-64 宿主机检查 `ls -l /dev/kvm`。Docker 需要能把这个设备交给虚拟机承载容器。控制台的「检测到 KVM」表示系统暴露了对应内核模块，实际设备权限以启动结果为准。若 Docker 所在的主机本身也是虚拟机，需要上层开放嵌套虚拟化。

默认模板分配给 Windows 4 核、8192 MiB，给 Linux 容器 2 核、2048 MiB。每台虚拟机的承载容器内存上限额外增加 512 MiB 供 QEMU 使用。两套这样的环境合计内存上限约 21 GiB，另需为宿主机和常驻服务留出余量。差分盘按写入量增长，占用 Docker 的存储空间。

## 2. 导出 Worker

在 DevHub 项目根目录使用带 Buildx 的 Docker 构建并导出文件。当前工作区若已有对应版本的 `dist/devhub-worker.exe`，可以直接用它制作 Windows 模板。

```sh
docker build --target workers --output ./dist .
```

也可从源码直接构建。

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/devhub-worker.exe ./cmd/worker
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/devhub-worker ./cmd/worker
```

Windows 使用 `devhub-worker.exe`，Linux 虚拟机使用 `devhub-worker`。普通开发容器会自动注入 Linux Worker，无需这一步。

## 3. 制作基盘

使用一台能够编辑虚拟机的主机准备系统。基盘需为独立、无父盘依赖的 qcow2 文件。机器类型为 Q35，磁盘接 SATA，网卡用 e1000e，显示设备用标准 VGA。引导方式须和模板中的 `firmware` 一致。`desktop` 默认使用 OVMF UEFI，也可改为 `bios`。当前启动参数未配置虚拟 TPM 或 Secure Boot，请选择适配这些设备和固件的系统镜像。

### Windows 桌面

1. 将 `devhub-worker.exe` 复制到 `C:\DevHub\`，配置测试账号、桌面分辨率、应用和依赖。使用单独的测试系统，不在镜像中保留个人资料或生产凭据。
2. 在该账号已登录的 PowerShell 中试运行下面的命令，确认 Worker 可以启动。

   ```powershell
   Set-Location C:\DevHub
   .\devhub-worker.exe guest
   ```

3. 为测试账号设置登录后启动。可在任务计划程序中选择「只在用户登录时运行」，触发器选择该用户登录时，程序为 `C:\DevHub\devhub-worker.exe`，参数为 `guest`，起始目录为 `C:\DevHub`。如果准备自动化无人值守测试，模板启动后需要能进入这个已解锁的交互桌面。后台服务会话无法代替交互桌面。
4. 确保网卡使用 DHCP，并在该隔离来宾内允许从 QEMU 转发到 Worker 的 TCP 17671。不要向宿主机或外网发布该端口。测试时可以在来宾里访问 `http://127.0.0.1:17671/ping`，成功会返回 `ok`。
5. 关闭系统，复制完整基盘到 `images/windows.qcow2`。不要复制处于运行或休眠状态的虚拟机磁盘。

桌面操作使用主屏幕的物理像素坐标，截图和鼠标坐标对应。目标窗口应和 Worker 运行在同一交互桌面，权限也要匹配。锁屏、UAC 安全桌面或较高权限的应用会影响操作。参见 [Microsoft 的 SendInput 说明](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-sendinput)。

### Linux 虚拟机

将 `devhub-worker` 放到来宾的 `/usr/local/bin/`，确保具有可执行权限。在可写的工作目录启动 `/usr/local/bin/devhub-worker guest`，并配置随系统启动。Linux 来宾使用命令、文件和进程工具，不提供桌面截图和键鼠。创建 `templates/kernel.yaml` 可将下面的模板加入控制台。

```yaml
name: Linux 内核测试
description: 独立 Linux 内核与磁盘
machines:
  - role: server
    kind: vm
    os: linux
    image: linux.qcow2
    firmware: uefi
    cpu: 2
    memory: 4096
```

将基盘放在 `images/linux.qcow2`，执行 `docker compose restart runtime` 重新载入模板。仅添加模板已引用的磁盘文件时，无需重启服务。

## 4. 联调与验收

在控制台创建「跨平台联调」环境。看到「运行中」后，打开 `client` 的机器详情，确认 Worker 已连接，再查看「桌面截图」。从 Agent 执行 `exec`，目标填 `环境ID/client`，命令填 `whoami`，结果应为准备镜像时的交互用户。

每台虚拟机运行在自己的容器中。QEMU 使用[用户态网络](https://www.qemu.org/docs/master/system/devices/net.html)，把承载容器本机的 `127.0.0.1:17671` 转入来宾。容器中的 `docker exec` 调用会经此前往 Worker。`guest` 模式可执行命令且没有独立身份验证，只适合运行在这个隔离网络内。不要在连接办公网的物理机上直接运行 `guest`。

- **Windows 访问 Linux**。让 Linux 服务监听 `0.0.0.0:9000`。在 `env_status` 中查找 `环境ID/server` 的 `ip`，从 Windows 访问该 IP 的 9000 端口。若来宾 DNS 可以解析角色名，也可以直接用 `server:9000`。
- **Linux 主动连接 Windows**。若客户端需要接收回调，在虚拟机配置中填写允许同环境访问的 TCP 端口，或给模板的 `client` 机器添加 `ports: [9001]`。让 Windows 应用监听相应端口并在来宾防火墙放行。Linux 容器即可访问 `client:9001`。QEMU 在承载容器内做同端口转发，不在宿主机发布端口。控制台显示的是承载容器的 IP。默认不转发应用端口，`17671` 专用于 Worker。
- **启动后一直未就绪**。查看承载容器的运行日志。先核对 KVM、基盘格式和固件，再检查系统是否能启动到已登录桌面，以及 Worker 的启动项、网卡驱动和来宾防火墙。`healthy` 只表示 Worker 已响应，应用自身仍需单独验证。

停止或重启机器保留差分盘。重置、释放环境或移除机器会清除其差分盘。保留仍在被实例引用的基盘，不要原地替换。更新基盘时使用新文件名并编辑模板，待旧环境释放后再移除旧文件。有关差分盘的机制可查阅 [QEMU 磁盘镜像文档](https://www.qemu.org/docs/master/system/images.html)。
