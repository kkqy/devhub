# 虚拟机与镜像中心

每套 `desktop` 环境包括 Linux 开发容器 `server` 和 Windows 桌面 `client`。管理员只需要为一个版本制作一次 Windows 基盘。此后每个任务独享差分盘、固件状态和网络。Agent 用 `vm_images` 查询已就绪的基盘，用 `env_acquire` 申请环境。

## 准备主机

在 Linux x86-64 宿主机上检查 `ls -l /dev/kvm`。Docker 需要能把这个设备交给虚拟机承载容器。控制台的「检测到 KVM」表示系统暴露了对应内核模块，实际设备权限以启动结果为准。若 Docker 所在的主机本身也是虚拟机，需要上层开放嵌套虚拟化。

没有 KVM 时，管理员可以在「系统设置 → 宿主机与调度」选中目标主机，将「虚拟机加速方式」改为「软件模拟 · TCG」并保存。设置适用于新创建的虚拟机和制作机，无需重启。选择「跟随节点」时使用该节点的 `DEVHUB_VM_ACCEL` 默认值。软件模拟适合验证安装流程，速度明显低于硬件加速。

Compose 直接拉取包含 Windows Worker、辅助光盘工具、OVMF 和虚拟 TPM 的运行镜像。虚拟机与制作机共用该镜像的版本。更新请参考[升级说明](operations.md#升级)。

使用 KVM 时，新建 Windows 虚拟机的启动健康检查宽限期为 5 分钟。使用软件模拟时，虚拟机的启动宽限期为 15 分钟，停止或重启时 Docker 最多等待 5 分钟让系统正常关机。宽限期内仍会检查连接，Worker 一旦响应就会显示已连接。已有虚拟机沿用创建时的设置。

使用 MCP 读取小型文本文件时可以直接调用 `file_read`。需要启动 PowerShell 时，可为 `exec` 单独指定 `timeout_seconds`，尤其是刚进入桌面时。

默认给 Windows 分配 4 核、8192 MiB，给 Linux 容器分配 2 核、2048 MiB。每台虚拟机的承载容器内存上限额外增加 512 MiB 供 QEMU 使用。默认系统盘容量为 96 GiB，文件按写入量增长。预留 ISO、基盘与各任务写入所需的磁盘空间。

### 估算并行任务的内存

| 工作负载 | 容器内存上限合计 |
| --- | ---: |
| 制作一份基盘，Windows 分配 4096 MiB | 4.5 GiB |
| 一套默认跨平台环境 | 10.5 GiB |
| 两套默认跨平台环境 | 21 GiB |

调度器按上限预留容量，默认再给宿主机保留 4096 MiB，同时运行的虚拟机最多 2 台，制作机也占一个名额。同一环境要求所有机器能放在同一节点。新申请排队时，可在「宿主机与队列」里查看原因。管理员可通过主机卡片上的「调度设置」即时调整预留内存、虚拟机上限和内存压力阈值。参见 [调度配置与告警](operations.md#容量和租约)。

制作基盘会额外运行一台临时虚拟机。内存紧张时，先完成制作，再逐个启动测试环境。在「创建环境 → 环境模板」中选择「自定义配置」，可以调整每台机器的内存。还需为宿主机、Docker 和其他应用留出余量。

Linux 上可用 `free -h` 查看 `available` 列。若系统已经变慢，可用 `cat /proc/pressure/memory` 查看[内存压力](https://docs.kernel.org/accounting/psi.html)。如果 `full` 一行的 `avg10` 持续升高，先停止不再使用的测试机，等压力回落后再启动下一台。停止机器会保留测试数据，释放环境会清除数据。

## 自动制作 Windows 基盘

![镜像中心演示页面，右上角可制作基盘，安装介质区域提供微软下载和上传 ISO](image-center.png)

1. 进入「镜像中心 → 制作 Windows 基盘」。已选择缺少 Windows 基盘的模板时，也可在创建环境的表单里直接点「制作基盘」。
2. 选择安装介质。微软来源会自动下载 ISO，已有同名文件时直接复用。使用本地 ISO 时，选择与介质一致的安装语言和系统映像索引。当前自动应答面向简体中文或美国英语的 Windows x64 桌面。其他发行版、需要额外驱动或产品密钥的介质可能需要在控制台中操作。
3. 默认模板使用 `windows.qcow2`。可调整 CPU、内存和磁盘大小。制作机至少需要 2 核、4096 MiB 内存和 64 GiB 磁盘。使用微软评估版时，可选择「联网激活评估版」。想在基盘里预装测试软件时，勾选「保存前暂停」。两个选项相互独立，默认都不勾选。
4. 阅读并确认适用的 Windows 许可后点「开始制作」。关闭浏览器不会中止后台下载和制作。虚拟机启动后，可从任务卡点「进入桌面」，点击画面后输入，工具栏可以向来宾发送 Ctrl+Alt+Del。可通过钥匙图标查看此基盘的专用测试账号。
5. 首次安装时虚拟机不连接外网，保留 DevHub 与 Worker 的通信。自动登录并取得桌面截图后，Worker 调用 Windows 完整关机命令。DevHub 移除安装介质和应答盘，恢复网络，再从系统盘独立启动。这个过程不会关闭 Windows 更新。
6. 默认流程会验证自动登录、Worker 连接和桌面截图，随后完整关机并保存基盘。如果勾选了「保存前暂停」，任务会在联网桌面就绪后显示「等待确认保存」。进入桌面安装软件，保存文件并关闭应用，然后点「验证并保存」。DevHub 会再完整关机并启动一次，通过相同的验证后保存。等基盘出现在列表中，再创建环境。

### 选择介质

| 来源 | 使用方式 |
| --- | --- |
| 微软官方下载 | 制作时直接选 Windows 11 企业版或企业版 LTSC 2024，简体中文或美国英语。也可先在「安装介质 → 微软下载」单独下载 |
| 本地文件 | 在「安装介质 → 上传 ISO」选择文件。上传期间保持页面和窗口打开，关闭弹窗会取消本次上传 |
| 宿主机目录 | 将完整的 `.iso` 文件放入项目 `images/` 根目录，在镜像中心刷新。大文件可先在目录外复制完毕再移入 |

下载地址来自[微软评估中心](https://www.microsoft.com/zh-cn/evalcenter/download-windows-11-enterprise)。请只使用可信的系统介质。程序检查文件格式与下载长度，发行方提供的完整性校验值可另行核对。

微软下载会在 `images/` 保存已下载的部分文件及服务器的版本标记。手动暂停、网络中断或运行服务重启后，任务会保留进度，等待你点「继续下载」。服务器支持续传且文件版本一致时，会从已写入的字节位置继续。若服务器改为返回整份文件，则从头写入。返回范围不匹配时保留原进度并显示错误。

浏览器上传中断需重新上传。使用 Nginx 或 Caddy 时请确保反代允许整个 ISO 的请求体大小和上传时间，也可直接使用宿主机目录。

### 联网激活评估版

仅选择「微软官方 · x64 评估版」中的版本时提供此选项，已下载的同名 ISO 会直接复用。选择「本地 ISO」时不提供。默认情况下 DevHub 不发起激活，Windows 恢复联网后仍可自行联系微软。

勾选后，首次联网登录时会执行一次激活任务。如果系统尚未激活，Windows 会通过[内置激活接口](https://learn.microsoft.com/en-us/previous-versions/windows/desktop/sppwmi/activate-softwarelicensingproduct)联系微软。系统报告已授权后，任务继续预装或保存。日常克隆机不会重复运行这项任务。

DevHub 在 KVM 下最多等待 10 分钟，在软件模拟下最多等待 30 分钟，收到激活结果就立即处理。若激活失败或超时，DevHub 会保留联网桌面并暂停保存。

软件模拟时，Windows 可能已激活，脚本仍在等待系统返回结果。点「进入桌面」，在「设置 → 系统 → 激活」中检查状态。如果已激活，等激活窗口关闭后直接点「验证并保存」。此时只会重新验证桌面和 Worker，不会再次申请激活。

根据[微软的安装指南](https://www.microsoft.com/zh-cn/evalcenter/evaluate-windows-11-enterprise)，评估期为 90 天，未能激活或评估期满时系统会每小时关机。DevHub 不提供许可或激活密钥。各虚拟机的许可状态以 Windows 实际显示为准。

### 安装中断后怎么办

关闭浏览器不影响安装。重启 DevHub 运行服务后，仍在运行的安装机可以重新关联到原任务。可点「进入桌面」查看 Windows 的实际进度。自动重启后，下一阶段的进度可能从 0% 开始。

如果安装机在首次配置期间断电，Windows 可能显示「Windows 无法完成安装」。此时请放弃失败的制作任务，用原来的 ISO 重新制作。放弃会清除安装机及临时磁盘，已下载完成的 ISO 会保留。若安装程序只是在等待输入，可以通过桌面检查语言、版本和介质。

### 账号、备份和更新

- DevHub 为每个基盘生成一个随机密码，登录用户为 `DevHub`，具有该测试系统的本地管理员权限。Windows 会使用这个账号自动登录。Worker 在交互桌面内运行。用同一基盘克隆的机器继承相同的初始凭据，适用于可信团队的隔离测试。
- 常规状态和 `vm_images` 不返回密码。后台的账号查看接口仅供管理员使用。未配置任何账号或共享令牌时，能访问管理接口的人也能读取测试密码。账号记录保存在 `data/devhub.db`，基盘和制作中的应答盘也含登录信息。请妥善管理备份和访问权限。
- 完成后，`images/windows.qcow2` 是只读父盘，`images/windows.qcow2.state/` 存放配套的 UEFI 变量和虚拟 TPM 状态。保持它们同名、在同一目录下，一起备份和迁移。每台虚拟机在自己的容器中创建副本和差分盘。安装用的辅助光盘不会附加到日常任务。
- 上传和保存只允许使用新文件名。更新系统时制作新版本，在后台修改模板的 `image` 即可切换。启用[本地模板目录](operations.md#本地模板目录)后，直接编辑 `templates/` 中的文件需执行 `docker compose restart runtime`。同名的后台版本优先。模板配置本身不占用基盘。只要环境、快照或制作任务仍引用原基盘，后台就拒绝删除。使用中的 ISO 同样受保护。不要直接在宿主机替换被引用的文件。
- 放弃未完成的下载会清除对应分片。删除已发布的基盘会同时清除其配套的固件状态和测试账号记录。

## 从 Linux 云镜像制作基盘

只需要编译和运行普通 Linux 程序时，优先选择开发容器。需要独立内核、启动过程或系统服务时，可以用以下流程。

1. 自行准备一份可信的 x86-64 qcow2 云镜像，按发行方说明校验后放入中心主机的 `images/`。要求支持 cloud-init 的 NoCloud 数据源和 systemd，首次启动能读取 SATA 光盘，系统中有 `mount`、`install` 等基础工具。请选择适配当前固件的原始云镜像。流程不下载发行版，也不需要手动登录系统。
2. 在「镜像中心 → 制作 Linux 基盘」选择原始文件、相匹配的 BIOS 或 UEFI，指定新的 `.qcow2` 文件名和版本说明。默认 2 核、2048 MiB。
3. DevHub 转换到独立磁盘，挂载带初始化配置和 Linux Worker 的光盘。cloud-init 将 Worker 安装到 `/usr/local/bin/devhub-worker`，启用 `devhub-worker.service` 并将工作目录设为 `/workspace`。无需从外网下载 Worker。
4. 首次启动检测到 Worker 后，DevHub 关闭虚拟机，移除光盘，再次开机验证，最后关机并发布。已用 Debian 13 的 amd64 通用云镜像验证此流程。首次引导卡住时，检查所选镜像的 NoCloud 支持、固件和初始化输出。

## 另存基盘与升级

在中心节点创建一台虚拟机，安装需要的软件，移除任务专用数据并完整关机。管理员可在该机器的详情选择「另存为基盘」，填写新名字和版本说明。DevHub 复制差分盘，再将修改与原基盘合并。完成后新版本可以独立使用，原环境仍使用旧版本。Windows 会保留相应的固件、TPM 状态和原基盘的账号记录。若在虚拟机内自行改过密码，管理端记录不会同步更新。

升级 DevHub 只会更新新创建的容器与新制作的镜像。已有虚拟机内的 Worker 由其系统盘决定。需要新版工具时，可从新版本重新制作基盘，或用以下方法导出 Worker 并在测试副本中更新、重启和验证。检查 `worker_info` 和 `env_wait`，确认后另存新基盘。先用单独的环境测试新版本，再更新模板。正在使用的基盘不要原地替换。

例如，给自动安装的 Windows 基盘更新 Worker 时，先用旧基盘申请一台临时虚拟机。按下文的[导出 Worker](#导出-worker)准备新程序，在开发机上运行以下命令。用实际的环境 ID 和角色替换 `env-abc/client`，并核对上传前后的文件摘要。

```sh
sha256sum dist/devhub-worker.exe
dist/devhubctl upload env-abc/client dist/devhub-worker.exe 'C:\DevHub\updated.exe'
```

接着在临时虚拟机的「命令行」运行 `Get-FileHash C:\DevHub\updated.exe`。摘要相同后执行以下 PowerShell 命令，保留原文件以便回退。

```powershell
$ErrorActionPreference = 'Stop'
Set-Location C:\DevHub
Rename-Item .\devhub-worker.exe previous.exe
Rename-Item .\updated.exe devhub-worker.exe
```

完整关机再启动，确认 `worker_info` 返回新版本，验证后再关机另存。若更换后 Worker 未连接，仍可用「进入桌面」操作来宾系统，把旧文件改回原名并重新启动。只更新测试副本时，也可以直接释放该环境，原基盘不受影响。

基盘制作和另存由中心节点完成。要在其他节点调度，需将基盘和配套 `.state/` 一起复制到该节点的 `images/` 目录。后台列出各节点上报的可用文件，远端文件由该节点维护。更多说明见 [多节点部署与运维](operations.md)。

## 手工导入已有基盘

已有可用的独立 qcow2 基盘时，可直接放到 `images/`。手工准备系统时使用 Q35、SATA 磁盘、e1000e 网卡和标准 VGA。引导方式应与模板中的 `firmware` 一致。手工导入的普通镜像可显式选 `uefi` 或 `bios`，未指定时默认使用 BIOS。由 DevHub 制作的 Windows 基盘使用带虚拟 TPM 和安全启动配置的 UEFI。

### 导出 Worker

自动制作基盘和普通 Linux 开发容器无需单独导出 Worker。手工安装时，可在部署目录从运行服务复制所需的程序。

```sh
mkdir -p dist
docker compose cp runtime:/devhub-worker ./dist/
docker compose cp runtime:/devhub-worker.exe ./dist/
```

在源码目录也可以使用带 Buildx 的 Docker 构建并导出两个文件。

```sh
docker build --target workers --output ./dist .
```

也可从源码直接构建。

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dist/devhub-worker.exe ./cmd/worker
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/devhub-worker ./cmd/worker
```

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

将 `devhub-worker` 放到来宾的 `/usr/local/bin/`，确保具有可执行权限。在可写的工作目录启动 `/usr/local/bin/devhub-worker guest`，并配置随系统启动。Linux 来宾的 Worker 提供命令、文件和进程工具。Web 可以通过虚拟机控制台看到来宾画面并发送键鼠。可在后台导入下面的模板，或启用[本地模板目录](operations.md#本地模板目录)并创建 `templates/kernel.yaml`。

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

将基盘放在 `images/linux.qcow2`。使用文件模板时，执行 `docker compose restart runtime` 重新载入模板。仅添加模板已引用的磁盘文件时，无需重启服务。

## 人工接管和录屏

在虚拟机的机器详情进入控制台。Web 从 QEMU 获取画面，因此系统还在启动、Worker 尚未连接时也能检查故障。接管后其他浏览器需等本次会话结束，MCP 的鼠标、键盘、窗口、控件、分辨率和剪贴板操作也会暂时返回 `desktop_busy`。关闭窗口归还控制权，异常断开后约 60 秒自动过期。命令与进程工具仍可使用，接管前请与执行测试的 Agent 协调。

支持录制的浏览器可点击「开始录屏」，最长 5 分钟。结束或关闭控制台后，浏览器会下载 WebM 文件。无人值守测试可改用 `exec.failure_shot` 或 `screenshot_save` 保留 PNG，详见 [Agent 桌面工具](agent.md#4-操作桌面并保留失败现场)。

## 联调与验收

在控制台创建「跨平台联调」环境。看到「运行中」后，打开 `client` 的机器详情，确认 Worker 已连接，再查看「桌面截图」。从 Agent 执行 `exec`，目标填 `环境ID/client`，命令填 `whoami`，结果应为准备镜像时的交互用户。

每台虚拟机运行在自己的容器中。QEMU 使用[用户态网络](https://www.qemu.org/docs/master/system/devices/net.html)，把承载容器本机的 `127.0.0.1:17671` 转入来宾。运行服务通过 Docker Engine 的 Exec 接口在承载容器内访问 Worker。`guest` 模式可执行命令且没有独立身份验证，只适合运行在这个隔离网络内。不要在连接办公网的物理机上直接运行 `guest`。

- **Windows 访问 Linux**。让 Linux 服务监听 `0.0.0.0:9000`。在 `env_status` 中查找 `环境ID/server` 的 `ip`，从 Windows 访问该 IP 的 9000 端口。若来宾 DNS 可以解析角色名，也可以直接用 `server:9000`。
- **Linux 主动连接 Windows**。若客户端需要接收回调，在虚拟机配置中填写允许同环境访问的 TCP 端口，或给模板的 `client` 机器添加 `ports: [9001]`。让 Windows 应用监听相应端口并在来宾防火墙放行。Linux 容器即可访问 `client:9001`。QEMU 在承载容器内做同端口转发。需要宿主机访问时另加 `publish: [9001]`，实际映射到节点本机回环地址的随机端口。控制台显示的是承载容器的 IP。默认不转发应用端口，`17671` 专用于 Worker。
- **启动后一直未就绪**。查看承载容器的运行日志。先核对 KVM、基盘格式和固件，再检查系统是否能启动到已登录桌面，以及 Worker 的启动项、网卡驱动和来宾防火墙。`healthy` 只表示 Worker 已响应，应用自身仍需单独验证。

停止或重启机器保留差分盘。重置、释放环境或移除机器会清除其差分盘。保留仍在被实例引用的基盘，不要原地替换。更新基盘时使用新文件名并编辑模板，待旧环境释放后再移除旧文件。有关差分盘的机制可查阅 [QEMU 磁盘镜像文档](https://www.qemu.org/docs/master/system/images.html)。
