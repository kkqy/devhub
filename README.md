# DevHub

为每个开发任务分配独立的测试环境。AI Agent 通过 MCP 申请环境、运行服务、操作桌面和收集结果，人可以从同一个 HTTP 入口查看和管理这些资源。DevHub 可独立部署，无需 remote-mcp。

两个任务都可以有一台 `server` 和一台 `client`，都让服务监听 `9000` 端口。每个环境都有自己的 Docker bridge 网络、容器可写层和虚拟机差分盘。Agent 记录分配到的环境 ID，用 `环境ID/角色` 指定机器，后续测试继续用同一套机器。

![DevHub 演示模式中的资源总览](docs/overview.png)

## 先跑起来

准备 Linux x86-64 主机、支持 API v1.44 的 Docker Engine 和 Docker Compose 2.24 或以上版本。首次部署时在空目录下载 [compose.yaml](compose.yaml)。已有仓库时跳过下载，在项目根目录操作。

```sh
curl -fL https://raw.githubusercontent.com/kkqy/devhub/master/compose.yaml -o compose.yaml
```

在同目录创建 `.env`，填写唯一管理员的用户名和密码。请在启动前填好示例中留空的密码。也可以从终端导出这两个环境变量。完整示例见 [.env.example](.env.example)。

```dotenv
DEVHUB_ADMIN_USERNAME=admin
DEVHUB_ADMIN_PASSWORD=
```

启动中心服务。

```sh
docker compose up -d
docker compose ps
```

Compose 从 GHCR 拉取 `ghcr.io/kkqy/devhub` 和 `ghcr.io/kkqy/devhub-runtime`，部署机无需安装 Go 或检出源码。若镜像需要授权，请先[登录 GHCR](docs/operations.md#部署镜像)。默认使用 `latest`，可以用 `DEVHUB_VERSION` 固定两个镜像的版本。

打开 [本机控制台](http://127.0.0.1:8080/)，用管理员账号登录。点「创建环境」，选「Linux 开发环境」。默认使用 `ubuntu:24.04`，第一次使用时会拉取本机没有的镜像。等机器详情显示 Worker 已连接，就可以从 Agent 执行命令。只运行容器时无需 KVM 和虚拟机磁盘。

| 用途 | 地址 |
| --- | --- |
| Web 控制台 | `http://127.0.0.1:8080/` |
| Agent 的 Streamable HTTP MCP 端点 | `http://127.0.0.1:8080/mcp` |
| 环境、实例和监控数据 | `GET /api/state` |
| 基盘、安装介质和制作进度 | `GET /api/images` |
| HTTP 进程存活检查 | `GET /healthz` |

`/healthz` 只说明入口进程在运行。排查引擎或运行服务连接时查看总览提示，或执行 `docker compose logs devhub runtime`。

### 系统设置

管理员从侧栏进入「系统设置」。在「宿主机与调度」添加和编辑节点、调整内存预算、并发虚拟机上限、加速方式及默认租期。在「访问管理」为每个 Agent 选择项目和角色，创建账号并复制一次性显示的访问令牌。修改保存到 `./data`，无需重启。已有部署请先看[升级说明](docs/operations.md#升级)。

![宿主机调度和项目账号管理](docs/scheduling.png)

控制台根据窗口大小布局，表格、表单和列表各自滚动。总览可展开实例列表。窄屏上通过顶部选项切换概况和列表，系统设置也可以分栏切换。

### 只预览管理界面

在项目根目录运行已编译的 `./dist/devhub demo`，或使用 Go 1.25 及以上版本执行 `go run . demo`，打开同一地址。演示用内存数据，不连接 Docker。未设置认证变量时可直接进入后台，体验系统设置、创建、启停、筛选和释放。新增宿主机只使用模拟数据。可以预览镜像中心，但无法实际下载或制作镜像、执行命令、传文件和操作桌面。退出即清空演示数据。若已有服务占用端口，可用 `DEVHUB_LISTEN=127.0.0.1:8090 go run . demo`。

## 选择测试环境

| 模板 ID | 分配的机器 | 适用场景 |
| --- | --- | --- |
| [linux](templates/linux.yaml) | Ubuntu 开发容器 `server` | 用户态程序、编译和接口测试 |
| [backend](templates/backend.yaml) | 开发容器 `server` 和 Redis 容器 `cache` | 服务端读写 `cache:6379` |
| [desktop](templates/desktop.yaml) | Ubuntu 开发容器 `server` 和 Windows 虚拟机 `client` | 客户端访问任务内服务、桌面回归 |

- 同一个账号在同一项目中用相同的 `task_id` 重试申请，会拿到原环境。省略标识时每次创建独立环境，名称可以相同。Linux 容器复用 Docker 镜像缓存，每个任务独立写入。
- 新环境默认从分配开始计时，8 小时到期停机并保留数据。可以续租、固定、整套启停。内存不足、压力升高或虚拟机名额已满时，新申请会排队，可以取消。在「宿主机与队列」查看原因。
- 管理员可在「宿主机与队列」打开目标主机的「调度设置」，调整系统预留内存、并发虚拟机上限和内存压力阈值，也能修改所有主机的新环境默认租期。保存后立即重新检查队列，已有机器和租约不受影响。详见[容量和租约](docs/operations.md#容量和租约)。
- 需要复现时先停止整套环境，再保存快照。可在原节点创建独立副本，也可以选择覆盖并启动原环境。快照保留容器文件、匿名数据卷和虚拟机磁盘，不保留进程内存。
- 可以在 Web 创建自定义组合，或为现有环境追加机器。需要独立内核的 Linux 测试可选择 `vm` 和 `linux`。管理员可在「环境模板」编辑、导入、导出 YAML，保存后立即生效。若要直接管理 YAML 文件，先[启用本地模板目录](docs/operations.md#本地模板目录)。现有环境保留申请时的机器配置。
- 开发容器默认注入 Linux Worker，工作目录为 `/workspace`，执行命令需要镜像提供 `/bin/sh`。可用 `command: ["/bin/sh", "-c", "…"]` 同时启动主程序，主程序退出会结束容器。`native: true` 保留镜像原有入口，适合 Redis 等配套服务，只提供实例操作和 Docker 日志。
- 虚拟机默认使用 `/dev/kvm`。没有硬件加速时，在「系统设置 → 宿主机与调度」为对应主机选择「软件模拟 · TCG」并保存。新建的虚拟机和基盘制作机会使用该设置。软件模拟下安装、启动和运行都会慢很多。

## 第一次使用 Windows 桌面

1. 进入「镜像中心」，点「制作 Windows 基盘」。可以选微软提供的 Windows 11 企业版或企业版 LTSC 评估 ISO，也可上传原版 ISO 或把它放到宿主机的 `images/` 目录后刷新。仓库没有附带 Windows。
2. 使用默认联调模板时保留文件名 `windows.qcow2`。选择微软评估版时，可勾选「联网激活评估版」，默认关闭。想装自己的软件时，勾选「保存前暂停」。
3. 确认适用的许可后开始制作。微软下载中断后，点「继续下载」恢复。DevHub 为每个基盘生成测试密码，离线安装 Windows 和 Worker，再联网启动并验证桌面。若选择了预装，或联网激活未成功，任务会暂停。进入桌面处理后点「验证并保存」。
4. 在基盘右侧点「创建环境」，或者选「跨平台联调」模板。后续任务从基盘创建独立的差分盘。若基盘还没就绪，申请会先返回缺少的文件名，不会预先分配其他资源。

管理员可在镜像中心查看生成的账号密码。能访问基盘或控制其副本的人也可能取得自动登录凭据。请只使用测试账号。镜像中心还可以将现有 Linux 云镜像制作为带 Worker 的基盘，或将中心节点已关机的虚拟机另存为独立版本。详见 [虚拟机与镜像中心](docs/virtual-machines.md)。

## 接入 Agent

在「系统设置 → 访问管理」新建角色为 Agent 的项目账号。在「MCP 接入」页复制当前地址和配置。将占位符换成该账号的令牌，管理员密码仅用于后台登录。

```json
{
  "mcpServers": {
    "devhub": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <项目访问令牌>" }
    }
  }
}
```

可以直接把下面的步骤交给 Agent。

> 用 DevHub 的 `linux` 模板申请一套环境，以当前任务编号作为 `task_id`，记录返回的环境 ID。用 `env_wait` 等待就绪。把项目同步到 `环境ID/server` 的 `/workspace`，执行测试并返回退出码、关键日志和产物。完成后释放本次环境。若要保留现场，停止环境并告诉我 ID 和租约到期时间。

[Agent 联调指南](docs/agent.md) 包含命令、Windows UI 自动化、文件同步、产物收集、快照和重试的示例。开发机可选用 `devhubctl` 传项目文件。下面两种构建方式选一种即可。

```sh
go build -o dist/devhubctl ./cmd/devhubctl
# 或用 Docker 构建 Linux x86-64 命令行工具
docker build --target cli --output type=local,dest=dist .
```

将项目访问令牌放在开发机的 `DEVHUB_TOKEN` 环境变量中。在项目目录执行 `dist/devhubctl diff 环境ID/server . /workspace` 预览差异，确认后改用 `sync`。默认排除 `.git`、`.env`、`.env.*`、`.tmp`、`node_modules`，不会读取 `.gitignore`。可用 `-exclude 'dist,images,data'` 排除其他内容。

## 访问和部署

- `DEVHUB_BIND` 默认是 `127.0.0.1:8080`。应用只提供 HTTP。将 Nginx 或 Caddy 的独立域名根路径指向这个入口，由反代处理证书。请转发 `Authorization` 和 MCP 请求头，并根据上传文件大小及最长命令耗时设置代理的请求体限制和超时。反代若在另一个容器中，需让它能访问 DevHub 的容器网络地址或宿主机监听地址。
- 管理员用户名和密码只从环境变量读取。修改 `.env` 后执行 `docker compose up -d`。可通过 `DEVHUB_TOKEN` 为同一管理员配置独立的 API 令牌。项目账号只有 Agent、项目运维、只读三种角色。登录页和 `/healthz` 可直接打开，Web、API 与 MCP 共用权限控制。详见[访问权限](docs/operations.md#访问权限)。
- 使用同一令牌的 Agent 会共享身份和权限。任务隔离用于避免并行测试互相干扰，适用于互相信任的开发团队。普通 Docker 容器共享宿主机内核，任务默认可出网。请将管理入口和有 Docker 套接字权限的运行服务放在可信范围内。参见 [Docker daemon 权限说明](https://docs.docker.com/engine/security/)。
- 其他 Docker 容器只显示基础信息与资源用量。启停、删除、读日志、文件和命令操作都只针对数据库记录和 Docker 标签一致的 DevHub 机器。Web 会在重置、释放、移除机器、放弃制作任务和删除镜像文件前列出清除范围，要求确认。MCP 和 HTTP API 收到明确的清除命令后直接执行。

可选的 [多节点部署与运维指南](docs/operations.md) 包含额外宿主机的 Compose 启动方式、项目账号、调度与内存预算、模板示例、升级、备份与恢复。

### 运行结构和数据

```text
浏览器 / AI Agent
       │ HTTP
       ▼
   devhub      Web · API 与 MCP 转发
       │ Unix 套接字
       ▼
   runtime     身份和权限校验 · 调度 · 环境管理 · MCP 工具 · SQLite · 指标采集
       ├─ HTTP ─ 其他宿主机上的 node ─ 该节点的 Docker Engine（可选）
       │ 本机 Docker Engine
       ├─ 任务 A 网络 ─ server 容器 · client 容器内的 QEMU/KVM
       └─ 任务 B 网络 ─ server 容器 · cache 容器
```

Compose 部署的两个常驻服务中，仅 `runtime` 挂载 Docker 套接字。它通过宿主机引擎创建同级容器。使用硬件加速时，每台虚拟机的承载容器单独映射 `/dev/kvm`。制作时 QEMU 在新磁盘上安装系统，日常任务使用只读基盘和独立差分盘。无需在管理容器内部再运行一套 Docker 引擎。

| 操作 | 结果 |
| --- | --- |
| 暂停、恢复 | 挂起和恢复容器内进程，包括 QEMU |
| 停止、启动、重启 | 保留容器层、磁盘和配置，进程状态会变化 |
| 移除机器 | 删除该机器和写入的数据，保留其他机器。最后一台需直接释放环境 |
| 重置环境 | 保留环境 ID，按照当前配置重建网络和全部机器，原实例 ID 和测试数据失效 |
| 释放环境 | 删除该环境的机器、匿名卷、差分盘和专属网络，保留缓存镜像和基盘 |

Compose 的目录均相对于部署文件，管理服务不创建 Docker 数据卷。`run/` 只存放入口与运行服务间的 Unix 套接字，无需备份。`data/devhub.db` 保存调度设置、节点连接令牌、项目令牌摘要、分配记录、操作历史、制作任务和测试账号密码。`images/` 保存安装介质、未完成的下载、制作中的磁盘、已发布的基盘及其固件状态。备份时还要考虑各节点的 Docker 镜像、机器可写层和卷，限制备份读取权限。管理页面显示最近 200 条操作，约每 5 秒采集一次指标，内存中保留约 1 小时的趋势。实例 CPU 的 100% 表示使用一个核心，虚拟机指标包含 QEMU 的开销。数据磁盘显示运行服务工作目录所在文件系统的占用。

`docker compose down` 只停止并移除管理服务，不回收动态创建的测试机器。卸载前请先释放环境并结束制作任务。保留 `data/`、`images/` 目录及 Docker 资源即可在服务重启后继续管理。启动时若发现中断的操作，控制台会显示失败原因，可检查后重置或释放。

## 开发和验证

镜像由 [GitHub Actions](.github/workflows/images.yml) 发布。需要验证本地修改时，参见[从源码构建镜像](docs/operations.md#从源码构建镜像)。

```sh
go test -race . ./internal/hub ./internal/workspace ./internal/winimage ./cmd/...
go vet . ./internal/hub ./internal/workspace ./internal/winimage ./cmd/...
GOOS=windows GOARCH=amd64 go vet ./cmd/worker
DEVHUB_ADMIN_USERNAME=check DEVHUB_ADMIN_PASSWORD=check docker compose config --quiet
DEVHUB_NODE_TOKEN=check docker compose -f compose.node.yaml config --quiet
```

真实隔离测试需要单独启动的 DevHub 和一个带 `/bin/sh`、`cat`、`socat` 的 Linux 镜像。下面的测试创建两个环境，在相同地址 `server:9000` 读回各自的任务内容，并验证文件传输、释放、暂停恢复、进程管理和重置。完成后回收本次创建的环境。

```sh
export DEVHUB_TEST_URL=http://127.0.0.1:8080
export DEVHUB_TEST_IMAGE=alpine/socat:latest
# 将 DEVHUB_TEST_TOKEN 设置为测试账号的访问令牌
go test -tags=integration -count=1 -v ./tests -run TestAgentIsolation
```

要验证命令行传输、模板初始化、批量命令、租约与快照，先构建 `devhubctl`，再执行下面的测试。可设置 `DEVHUB_TEST_NODE` 指定本机 `local` 或附加节点，快照和副本会留在同一台宿主机。

```sh
DEVHUB_TEST_CLI="$PWD/dist/devhubctl" go test -tags=integration -count=1 -v ./tests -run TestWorkspaceSnapshot
```

已有可用的 Windows 基盘时，可继续执行以下测试。它会临时分配一套环境，从 Windows 读取 Linux 服务返回的任务 ID，检查主屏截图的 PNG 格式和尺寸，最后释放环境。测试不发送键鼠输入。等待 Windows 启动并连接 Worker 时，测试在 KVM 下最多等待 6 分钟，在软件模拟下最多等待 20 分钟。

```sh
export DEVHUB_TEST_WINDOWS=windows.qcow2
# BIOS 基盘还需设置 DEVHUB_TEST_FIRMWARE=bios
go test -tags=integration -count=1 -timeout=30m -v ./tests -run '^TestWindowsDesktop$'
```

新基盘可加 `DEVHUB_TEST_AUTOMATION=1` 验证窗口、鼠标、UI Automation、剪贴板和失败截图。并行测试会同时申请两套环境，检查同端口服务与剪贴板隔离。先核对宿主机配额和可用内存。每台桌面默认 8192 MiB，可用 `DEVHUB_TEST_WINDOWS_MEMORY` 指定测试值。

```sh
DEVHUB_TEST_PAIR=1 go test -tags=integration -count=1 -timeout=30m -v ./tests -run '^TestTwoWindowsEnvironments$'
```

启用多节点和项目账号后，用两个同一项目的 Agent 令牌验证跨节点任务归属和 TCP 就绪检测。中心与附加节点都需要上述 Linux 测试镜像，并各有至少 256 MiB 可分配内存。

```sh
# 在当前终端设置 DEVHUB_TEST_AGENT_A 和 DEVHUB_TEST_AGENT_B
DEVHUB_TEST_NODE=lab-b go test -tags=integration -count=1 -v ./tests -run '^TestNodeAccess$'
```
