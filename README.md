# DevHub

为每个开发任务分配独立的测试环境。AI Agent 通过 MCP 申请环境、运行服务、操作桌面和收集结果，人可以从同一个 HTTP 入口查看和管理这些资源。DevHub 可独立部署，无需 remote-mcp。

两个任务都可以有一台 `server` 和一台 `client`，都让服务监听 `9000` 端口。每个环境都有自己的 Docker bridge 网络、容器可写层和虚拟机差分盘。Agent 记录分配到的环境 ID，用 `环境ID/角色` 指定机器，后续测试继续用同一套机器。

![DevHub 演示模式中的资源总览](docs/overview.png)

## 先跑起来

使用 Linux x86-64 主机、Docker Engine（需支持 API v1.44）和 Docker Compose 插件。在项目根目录执行以下命令。

```sh
cp .env.example .env
# 如果需要共享口令，在 .env 中填写 DEVHUB_TOKEN
docker compose up -d --build
docker compose ps
```

打开 [本机控制台](http://127.0.0.1:8080/)，点「创建环境」，选「Linux 开发环境」。默认使用 `ubuntu:24.04`，第一次使用时会拉取本机没有的镜像。等机器详情显示 Worker 已连接，就可以从 Agent 执行命令。只运行容器时无需 KVM 和虚拟机磁盘。

| 用途 | 地址 |
| --- | --- |
| Web 控制台 | `http://127.0.0.1:8080/` |
| Agent 的 Streamable HTTP MCP 端点 | `http://127.0.0.1:8080/mcp` |
| 环境、实例和监控数据 | `GET /api/state` |
| 基盘、安装介质和制作进度 | `GET /api/images` |
| HTTP 进程存活检查 | `GET /healthz` |

`/healthz` 只说明入口进程在运行。排查引擎或运行服务连接时查看总览提示，或执行 `docker compose logs devhub runtime`。

### 只预览管理界面

在项目根目录运行已编译的 `./dist/devhub demo`，或使用 Go 1.25 及以上版本执行 `go run . demo`，打开同一地址。演示用内存数据，不连接 Docker。可体验创建、启停、筛选和释放，可以预览镜像中心，但无法实际下载或制作镜像、执行命令、传文件和操作桌面。退出即清空演示数据。若已有服务占用端口，可用 `DEVHUB_LISTEN=127.0.0.1:8090 go run . demo`。

## 选择测试环境

| 模板 ID | 分配的机器 | 适用场景 |
| --- | --- | --- |
| [linux](templates/linux.yaml) | Ubuntu 开发容器 `server` | 用户态程序、编译和接口测试 |
| [backend](templates/backend.yaml) | 开发容器 `server` 和 Redis 容器 `cache` | 服务端读写 `cache:6379` |
| [desktop](templates/desktop.yaml) | Ubuntu 开发容器 `server` 和 Windows 虚拟机 `client` | 客户端访问任务内服务、桌面回归 |

- 同任务继续使用原来的环境 ID。重启机器会保留可写层。另一个任务即使同名，也会得到新 ID 和独立资源。重复使用的是 Docker 镜像缓存。
- 可以在 Web 创建自定义组合，或为现有环境追加机器。需要独立内核的 Linux 测试可选择 `vm` 和 `linux`。要复用配置，在 `templates/` 新建 YAML，执行 `docker compose restart runtime`。文件名是默认模板 ID，现有环境保留申请时的机器配置。
- 开发容器默认注入 Linux Worker，工作目录为 `/workspace`，执行命令需要镜像提供 `/bin/sh`。可用 `command: ["/bin/sh", "-c", "…"]` 同时启动主程序，主程序退出会结束容器。`native: true` 保留镜像原有入口，适合 Redis 等配套服务，只提供实例操作和 Docker 日志。
- 虚拟机默认使用 `/dev/kvm`。没有硬件加速时可在 `.env` 中设置 `DEVHUB_VM_ACCEL=tcg`，执行 `docker compose up -d` 让新配置生效。软件模拟下安装、启动和运行都会慢很多。

## 第一次使用 Windows 桌面

1. 进入「镜像中心」，点「制作基盘」。可以选微软提供的 Windows 11 企业版或企业版 LTSC 评估 ISO，也可上传原版 ISO 或把它放到宿主机的 `images/` 目录后刷新。仓库没有附带 Windows。
2. 使用默认联调模板时保留文件名 `windows.qcow2`。选择微软评估版时，可勾选「联网激活评估版」，默认关闭。想装自己的软件时，勾选「保存前暂停」。
3. 确认适用的许可后开始制作。微软下载中断后，点「继续下载」恢复。DevHub 为每个基盘生成测试密码，离线安装 Windows 和 Worker，再联网启动并验证桌面。若选择了预装，或联网激活未成功，任务会暂停。进入桌面处理后点「验证并保存」。
4. 在基盘右侧点「创建环境」，或者选「跨平台联调」模板。后续任务从基盘创建独立的差分盘。若基盘还没就绪，申请会先返回缺少的文件名，不会预先分配其他资源。

自动登录凭据随测试系统保存，能访问管理接口的操作者可查看测试密码。部署、备份和联调步骤见 [Windows 镜像中心与虚拟机指南](docs/virtual-machines.md)。

## 接入 Agent

在控制台「MCP 接入」页可以复制当前地址和配置。支持 HTTP 类型的客户端可以参考以下写法。启用令牌时需要加 `Authorization: Bearer <令牌>` 请求头。

```json
{
  "mcpServers": {
    "devhub": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp"
    }
  }
}
```

可以直接把下面的步骤交给 Agent。

> 用 DevHub 的 `linux` 模板为当前任务申请一套环境，记住返回的 ID。轮询 `env_status`，等 `server` 的 Worker 就绪。在这台机器的 `/workspace` 运行测试，返回退出码和关键日志。保存所需文件后释放本次环境。如果测试需要保留现场，把环境 ID 发给我。

[Agent 联调指南](docs/agent.md) 包含工具参数、Windows 客户端访问 Linux 服务、上传二进制产物、读取日志和回收环境的示例。

## 访问和部署

- `DEVHUB_BIND` 默认是 `127.0.0.1:8080`。应用只提供 HTTP。将 Nginx 或 Caddy 的独立域名根路径指向这个入口，由反代处理证书。请转发 `Authorization` 和 MCP 请求头，并根据上传文件大小及最长命令耗时设置代理的请求体限制和超时。反代若在另一个容器中，需让它能访问 DevHub 的容器网络地址或宿主机监听地址。
- `DEVHUB_TOKEN` 为空时，同一网络上能访问该入口的客户端都拥有管理权限。填写后，`/api/*` 和 `/mcp` 共用 Bearer 令牌，Web 登录令牌保存在当前标签页的 `sessionStorage` 中。静态登录页和 `/healthz` 可匿名访问。修改 `.env` 后执行 `docker compose up -d`。
- 持有同一令牌的 Agent 和操作者能管理全部 DevHub 环境。任务隔离用于避免并行测试互相干扰，适用于互相信任的开发团队。普通 Docker 容器共享宿主机内核，任务默认可出网。请将管理入口和有 Docker 套接字权限的运行服务放在可信范围内。参见 [Docker daemon 权限说明](https://docs.docker.com/engine/security/)。
- 其他 Docker 容器只显示基础信息与资源用量。启停、删除、读日志、文件和命令操作都只针对数据库记录和 Docker 标签一致的 DevHub 机器。Web 会在重置、释放、移除机器、放弃制作任务和删除镜像文件前列出清除范围，要求确认。MCP 和 HTTP API 收到明确的清除命令后直接执行。

### 运行结构和数据

```text
浏览器 / AI Agent
       │ HTTP
       ▼
   devhub      Web · 令牌校验 · API 与 MCP 转发
       │ Unix 套接字
       ▼
   runtime     环境管理 · MCP 工具 · SQLite · 指标采集
       │ Docker Engine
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

`data/devhub.db` 保存分配记录、操作历史、制作任务和测试账号密码。`images/` 保存安装介质、未完成的下载、制作中的磁盘、已发布的基盘及其固件状态。两个目录应一同备份，并限制读取权限。管理页面显示最近 200 条操作，约每 5 秒采集一次指标，内存中保留约 1 小时的趋势。实例 CPU 的 100% 表示使用一个核心，虚拟机指标包含 QEMU 的开销。数据磁盘显示运行服务工作目录所在文件系统的占用。

`docker compose down` 只停止并移除管理服务，不回收动态创建的测试机器。卸载前请先释放环境并结束制作任务。保留 `data/`、`images/` 目录及 Docker 资源即可在服务重启后继续管理。启动时若发现中断的操作，控制台会显示失败原因，可检查后重置或释放。

## 开发和验证

```sh
go test -race . ./internal/hub ./internal/winimage ./cmd/worker
go vet . ./internal/hub ./internal/winimage ./cmd/worker ./cmd/vm
docker compose config --quiet
```

真实隔离测试需要单独启动的 DevHub 和一个带 `/bin/sh`、`cat`、`socat` 的 Linux 镜像。下面的测试创建两个环境，在相同地址 `server:9000` 读回各自的任务内容，并验证文件传输、释放、暂停恢复、进程管理和重置。完成后回收本次创建的环境。

```sh
export DEVHUB_TEST_URL=http://127.0.0.1:8080
export DEVHUB_TEST_IMAGE=alpine/socat:latest
# 若启用了令牌，请另外设置 DEVHUB_TEST_TOKEN
go test -tags=integration -count=1 -v ./tests -run TestAgentIsolation
```

已有可用的 Windows 基盘时，可继续执行以下测试。它会临时分配一套环境，从 Windows 读取 Linux 服务返回的任务 ID，检查主屏截图的 PNG 格式和尺寸，最后释放环境。测试不发送键鼠输入。等待 Windows 启动并连接 Worker 时，测试在 KVM 下最多等待 6 分钟，在软件模拟下最多等待 20 分钟。

```sh
export DEVHUB_TEST_WINDOWS=windows.qcow2
# BIOS 基盘还需设置 DEVHUB_TEST_FIRMWARE=bios
go test -tags=integration -count=1 -timeout=30m -v ./tests -run TestWindowsDesktop
```
