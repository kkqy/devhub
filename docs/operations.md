# 部署和日常运维

默认的 [compose.yaml](../compose.yaml) 在单机上运行 HTTP 入口与本地运行服务。多节点部署保留这两个服务，每台额外的 Linux 宿主机只运行 [compose.node.yaml](../compose.node.yaml)。一个中心保存任务记录和配置，节点负责本机 Docker。按需启用以下配置即可。

## 部署镜像

准备 Linux x86-64、支持 API v1.44 的 Docker Engine 和 [Docker Compose 2.24 或以上版本](https://docs.docker.com/compose/how-tos/environment-variables/set-environment-variables/#use-the-env_file-attribute)。将 `compose.yaml` 放在独立目录，执行 `docker compose up -d`。部署机只需拉取 GHCR 镜像。若拉取提示 `denied`，请用具有包读取权限的 GitHub 账号执行 `docker login ghcr.io -u 用户名`，按提示输入具有 `read:packages` 权限的[个人访问令牌（经典）](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#authenticating-to-the-container-registry)。

| 镜像 | 用途 |
| --- | --- |
| `ghcr.io/kkqy/devhub` | HTTP 入口，包含编译进程序的 Web 页面 |
| `ghcr.io/kkqy/devhub-runtime` | 中心运行服务、附加节点、虚拟机和基盘制作机，共用 Worker、QEMU 和固件 |

配置写在 Compose 文件同目录的 `.env`，逐项说明见 [.env.example](../.env.example)。未创建 `.env` 也能启动中心。运行服务和附加节点会读取各自的整个 `.env`，请仅放本次部署需要的变量。HTTP 入口只转发两个认证变量。若用终端导出的变量配置调度、附加节点或加速方式，先取消对应 `environment` 行的注释。修改后执行 `docker compose up -d`。

- `DEVHUB_VERSION` 默认为 `latest`，对应最近一次主分支镜像发布。可填 `sha-` 加已发布的完整提交号，或已发布的版本标签，例如 `v1.0.0`。同一份配置同时选择入口、运行服务和新建虚拟机使用的镜像。附加节点单独设置相同的版本。
- `./data` 保存 SQLite 数据与备份，`./images` 保存镜像文件，`./run` 只存放进程间通信套接字。目录相对于 Compose 文件，没有需要迁移的 Compose 数据卷。只有连接宿主机 Docker 引擎的套接字默认使用绝对路径 `/var/run/docker.sock`，路径不同可设置 `DEVHUB_DOCKER_SOCK`。
- 三个默认模板随运行镜像提供。管理后台保存的模板在数据库中。需要自行维护文件时再[挂载模板目录](#本地模板目录)。

## 访问权限

在中心节点的 `.env` 中配置。示例中的值需替换为各不相同的随机令牌，JSON 数组写在同一行并放进单引号。使用 `docker compose up -d` 应用变更。

```dotenv
DEVHUB_TOKEN=替换为管理员令牌
DEVHUB_ACCOUNTS='[{"name":"qa","role":"operator","project":"shop","token":"替换为项目操作令牌"},{"name":"ci-1","role":"agent","project":"shop","token":"替换为任务令牌"},{"name":"report","role":"viewer","project":"shop","token":"替换为只读令牌"}]'
```

| 角色 | 可见范围 | 可以做什么 |
| --- | --- | --- |
| `admin` | 全部，包括非 DevHub 容器的基本信息 | 调整调度设置，管理 DevHub 环境、模板、基盘和制作任务，查看生成的测试密码 |
| `operator` | 指定项目内的全部环境和快照 | 管理项目环境、执行命令、操作桌面、读写文件、管理快照 |
| `agent` | 指定项目内，所属账号为自己的环境和快照 | 操作自己的任务，无法读写其他 Agent 的机器 |
| `viewer` | 指定项目内的环境、快照摘要和监控 | 只读。不能执行命令、读日志或文件、接管桌面、获取测试密码 |

- `DEVHUB_TOKEN` 对应名为 `admin` 的管理员。也可以仅配置 `DEVHUB_ACCOUNTS`。完全不配置账号时允许匿名管理，默认只监听宿主机 `127.0.0.1:8080`。有账号后，Web、MCP 和 CLI 使用同一组 Bearer 令牌。
- 项目名和账号名区分大小写。非管理员创建任务时，项目默认取账号配置。不同 Agent 应使用不同账号。需要轮换令牌时只改令牌值，保留账号名、项目名和节点名。
- 模板和可用基盘是共享资源。非管理员能看到机器规格，不能导出模板或管理镜像。能启动环境的账号可以在来宾中执行任意命令，能够接触模板注入的配置和基盘中的文件。不要在模板、基盘、快照或日志中保留生产凭据。
- 外部容器只供管理员查看，任何账号都不能通过普通机器操作管理它们。请限制 Docker 套接字、节点令牌和运行服务目录的读取权限。只应向可信的开发和测试人员提供服务。
- 反向代理应保留 `Authorization`、MCP 请求头和原始 URL 路径。CLI 将 `环境ID/角色` 中的斜杠编码为 `%2F`。按项目包与 ISO 大小设置请求体限制，并允许长命令和上传下载的超时。DevHub 仅提供 HTTP，证书由反代管理。

## 添加宿主机

在第二台 Linux x86-64 宿主机上单独保存 [compose.node.yaml](../compose.node.yaml)，使用与中心一致的镜像版本。为节点创建独立的 `.env` 并设置专用令牌。若只在本机运行反代，保留默认的 `127.0.0.1:8081`。直接连接时绑定中心能访问的内网地址，并仅允许控制中心访问。跨不可信网络时使用带 HTTPS 的反代。

```dotenv
DEVHUB_NODE_BIND=10.0.0.2:8081
DEVHUB_NODE_TOKEN=替换为节点专用令牌
DEVHUB_VM_ACCEL=kvm
```

```sh
docker compose -f compose.node.yaml up -d
docker compose -f compose.node.yaml ps
```

在中心主机 `.env` 中增加以下配置。节点名以小写字母开头，仅含小写字母、数字和短横线，最多 40 个字符。`local` 为中心本机保留。`url` 填中心容器可访问的服务根地址。令牌需与该节点一致，不能给 Agent 使用。

```dotenv
DEVHUB_NODES='[{"name":"lab-b","url":"http://10.0.0.2:8081","token":"替换为节点专用令牌","reserve_mib":8192,"max_vms":3,"pressure_percent":0.5}]'
```

1. 执行 `docker compose up -d`。在「宿主机与队列」检查新节点是否在线，核对内存、虚拟化能力和镜像列表。`host_resources` 可查询同样的调度信息。
2. Docker 镜像和基盘都在目标节点本地使用。将需要的 qcow2 文件和配套的 `.state/` 目录一起复制到它的 `images/`，不要覆盖已有版本。复制完再移入目标目录。自动调度时，同名文件应代表同一版本。普通手工导入的基盘请在模板里明确系统及固件。
3. 创建环境时可指定 `node`。自动选择时先检查基盘和加速方式，再从满足预算的节点中选择可分配内存最多的一台。容器、虚拟机和专属网络始终在同一节点，已经部署的环境不会自动迁移。断线后先恢复节点，其他健康节点仍可接收新任务。
4. 节点下线前，先导出所需测试结果，处理该节点的环境、排队请求和快照。移除配置会让原记录无法操作。若误删，按原名称和原 Docker 数据重新接入。每台宿主机应只由一个中心调度。

## 容量和租约

管理员打开「宿主机与队列」，在目标主机上选择「调度设置」。例如，要给系统留出 6 GiB 内存，在「系统预留内存」中填入 `6144`，核对下方换算结果并保存。预留内存、并发虚拟机上限和内存压力阈值只作用于选中的主机。新环境默认租期对所有主机生效。

![将本机的系统预留内存设置为 6 GiB](scheduling.png)

保存后立即重新检查排队的环境和基盘制作任务，无需重启。降低配额不会关停正在运行的机器。已申请的环境保留原租期，包括排队中的环境。只有管理员可以更改设置，未配置令牌或账号时访问者有管理员权限。

### 部署默认值和后台设置

| 中心配置 | 默认值 | 作用 |
| --- | ---: | --- |
| `DEVHUB_RESERVE_MIB` | 4096 | 每台宿主机为操作系统和其他程序保留的可用内存 |
| `DEVHUB_MAX_VMS` | 2 | 同时运行的虚拟机上限，含暂停中的虚拟机和制作机。设为 0 则不分配虚拟机 |
| `DEVHUB_PRESSURE_PERCENT` | 1 | 内存压力阈值，填 0.01 到 100 之间的百分比数值。例如 `0.5` 表示 0.5% |
| `DEVHUB_LEASE_MINUTES` | 480 | 新环境默认租期，设为 0 时默认不限时。单次正数租期最多 525600 分钟 |

中心的 `.env` 提供默认值，`DEVHUB_NODES` 中每个节点还可以指定 `reserve_mib`、`max_vms` 和 `pressure_percent`。后台只将修改过的项保存在中心的 `data/devhub.db` 中，重启后仍优先使用。点击某项的「恢复默认」再保存，该项将跟随节点或中心的部署配置。修改 `.env` 文件后仍需运行 `docker compose up -d` 应用部署变更。演示模式退出时清空所有设置。

管理员也可用 `GET /api/nodes/local/settings` 查看部署默认值 `defaults` 和单独设置的值 `overrides`。对同一路径发送 `PATCH` 请求，只提交要修改的项即可。例如 `{"reserve_mib":6144,"max_vms":null}` 会预留 6 GiB，并恢复默认的虚拟机上限。`pressure_percent` 表示本机阈值，`default_lease_minutes` 表示全局租期。管理其他节点时，把 `local` 换成对应节点名。

### 资源分配和排队

每个容器按内存上限计入预算。每台虚拟机按指定内存加 512 MiB 计入预算。已被当前物理内存用量覆盖的部分不会再重复扣除。尚未实际用满的预算仍为该任务保留。暂停不释放额度，停机可以释放。CPU 限制按每台机器生效，调度器不预留独占 CPU 核。

- 新申请和正式开始制作基盘前检查资源。容量不足或 Linux 的内存压力 `full avg10` 达到该节点阈值时暂停新增分配。这个百分比衡量最近 10 秒内所有活跃任务因等待内存而同时停顿的时间占比，与已用内存占比不同。队列按创建时间复查。暂时放不下的大任务不会挡住能放下的小任务。长时间等待时请查看所需内存、节点上限和可用基盘。缺所有可用基盘或未配置所需的加速方式时会在创建前返回原因。
- 追加、启动、重置和恢复会检查目标节点能否承担新增用量，不足时拒绝本次操作。运行中的机器不会仅因压力升高被自动终止。若其他程序突然吃掉内存，管理员仍需主动停止不再使用的测试机。
- 租约从首次分配开始计时，排队时间不占用租期。续租从当前时间计算。执行命令不会隐式续租。长任务请主动续租或固定。到期后自动停机，磁盘和容器数据保留，重新启动时重新计算租期。释放才会删除环境。
- 任务标识以账号、项目和 `task_id` 为范围。相同标识重复申请会返回原记录。取消适用于排队和首次创建。首次创建失败时会尝试清理本次已登记的机器和网络。清理完成后可以重试。残留资源需先检查，重置、恢复、释放和移除机器前请取回必要数据。

## 模板和端口

### 本地模板目录

默认直接使用镜像内的模板。要从文件维护模板，已有 `templates/` 的部署请保留原文件。全新部署可先在中心启动后执行 `docker compose cp runtime:/templates/. ./templates/`，把三个内置模板复制出来。

取消 `compose.yaml` 中 `- ./templates:/templates:ro` 的注释，执行 `docker compose up -d`。本地目录会替换整个内置目录。之后编辑 YAML 并执行 `docker compose restart runtime` 重新加载。

### 后台管理

管理后台可用 YAML 新建、导入、复制和编辑模板。管理员保存的版本放在 SQLite 中，优先于同 ID 的 `templates/*.yaml`。删除后台版本后恢复对应的文件版本。改动仅影响新申请。下面的示例需要目标节点可用的 Ubuntu 和 Redis 镜像。

```yaml
id: shop-ci
name: 订单服务测试
description: 服务端和独立的 Redis 缓存
machines:
  - role: server
    kind: container
    image: ubuntu:24.04
    cpu: 2
    memory: 2048
    env:
      CACHE_HOST: cache
    init: |
      mkdir -p /workspace/results
      echo "$CACHE_HOST" > /workspace/cache-host
    publish: [9000]
  - role: cache
    kind: container
    image: redis:7-alpine
    native: true
    cpu: 1
    memory: 512
    ready: cache:6379
```

`env` 适用于容器。`init` 需要 Worker，用 Linux Shell 或 Windows PowerShell 执行，首次创建和重置时运行，普通重启和从快照恢复的机器不会重复执行。`ready` 由 `env_wait` 做 TCP 探测。原生服务需要同环境内至少一个 Worker 代为探测。若应用由 Agent 同步后才启动，先等待 Worker，再用 `network_check` 或 `log_wait` 检查应用。

容器默认只通过任务网络互访。`publish` 会在宿主机 `127.0.0.1` 随机映射 TCP 端口，实际映射见实例详情或 `env_status`。虚拟机还须用 `ports` 列出要转发的来宾端口。`17671` 为 Worker 保留。应用需自行监听相应的网络接口。

## 监控与排错

运行服务约每 5 秒采样。节点趋势在内存保留约 1 小时，实例详情显示近期 CPU 和内存变化。可通过 `machine_usage` 查看更长的实例趋势，以及 Docker 报告的可写层逻辑大小。后者不包含数据卷、基盘和镜像层。节点的磁盘使用率对应运行进程工作目录所在的文件系统。请另外检查宿主机 Docker 数据目录和 `images/` 的剩余空间。

「宿主机与队列」会显示节点离线、内存压力、可分配内存低于 512 MiB 和磁盘使用超过 90% 等提示。标有 DevHub 环境标签但无法与数据库中的机器记录匹配的容器会列为待核对资源，管理员只能查看。先核对节点名、Docker 完整 ID、标签、分配记录和备份。不要按容器名批量删除。

```sh
docker compose ps
docker compose logs --tail 100 devhub runtime
# 在额外节点上查看运行日志
docker compose -f compose.node.yaml logs --tail 100 node
```

`/healthz` 只反映入口进程。`GET /api/resources` 查看各节点预算，`GET /api/state` 获取当前账号可见的任务、实例、告警和事件。机器详情可查看 Worker 版本、执行命令、浏览文件和下载结果。原生容器没有 Worker。

## 备份和恢复

运行中的控制中心可导出一份独立的 SQLite 数据库。命令只在能访问运行服务文件的主机上执行，输出备份文件名。

```sh
docker compose exec -T runtime /devhub backup
```

文件位于宿主机的 `data/backups/`。直接运行二进制时，使用与运行服务相同的 `DEVHUB_DATA` 执行 `devhub backup`。仅保留命令成功返回的文件。数据库包括模板修改、环境记录、快照索引、制作任务、历史事件和自动登录密码。文件未加密，请限制读取并保存到受保护的位置。

**仅备份数据库无法恢复测试数据。** 如果要在另一台主机复现测试，优先导出项目、测试产物、模板和独立基盘。环境冷快照依赖原节点的 Docker 镜像和测试数据，适合本机回滚。

完整备份建议在维护窗口进行。

1. 停止新申请，确认无排队、制作、导出或其他变更任务。保存必要的产物，停止环境并等待关机。
2. 执行备份命令，再用 `docker compose stop` 停止中心。备份 `data/`、`images/`（包括隐藏的 `.snapshots/` 和配套固件）、自行挂载的 `templates/` 和受保护的部署配置。其他节点也分别备份各自的镜像目录。
3. 同步保存各节点 Docker 资源。环境记录引用容器与网络 ID。快照包含名为 `devhub-snapshot` 的本地 Docker 镜像以及匿名卷的 tar 归档。需要原地完整恢复时，使用能够保留 Docker 引擎数据和资源 ID 的宿主机级一致性备份。不要直接清理这些镜像。
4. 恢复前停止中心，另行保留当前数据。将同一时间点的 Docker 数据、项目目录、节点配置和数据库放回原位置。若使用单独的数据库备份，将副本放入独立恢复目录并命名为 `devhub.db`，不要混入其他版本的 SQLite 日志文件。确认所需的节点名称、目录与基盘均正确，再启动节点和中心。
5. 在控制台核对节点、原环境的机器与快照。先用副本验证应用和文件，不要在数据不完整时重置原环境。只有数据库记录时，请用模板、基盘和项目文件重新申请。

## 升级

先备份，核对本地配置与[示例](../.env.example)的差别，保留已有令牌、目录和 Compose 项目名。**从本地构建版切换时**，换用新 Compose 文件。若使用了本地 YAML 模板，请先启用[模板目录映射](#本地模板目录)，否则只会看到内置模板和数据库中保存的版本。旧版的 `control` 卷只存放套接字，升级时无需复制。

各节点和中心在各自的部署目录内执行以下命令。使用固定版本时先更新各自 `.env` 的 `DEVHUB_VERSION`。

```sh
# 在每个附加节点上执行
docker compose -f compose.node.yaml pull
docker compose -f compose.node.yaml up -d

# 在中心执行
docker compose pull
docker compose up -d
docker compose ps
```

已有环境没有设置到期时间的，升级后继续保留。已有容器和虚拟机不会自动替换 Worker。新功能需要新版 Worker 时，请在新环境验证后再切换模板。详见[基盘升级](virtual-machines.md#另存基盘与升级)。

## 从源码构建镜像

在装有 Go、Docker 和 Buildx 的 Linux x86-64 开发机上，从项目根目录运行以下命令。标签 `dev` 只供本机验证。

```sh
sh scripts/build-images.sh
VERSION=dev docker buildx bake --file docker-bake.hcl --load
DEVHUB_VERSION=dev docker compose up -d --pull never
```

[发布工作流](../.github/workflows/images.yml)在 `master` 上的构建输入变更、推送以 `v` 和数字开头的标签或手动触发时运行。仅改文档或测试不会触发主分支发布。Actions 缓存 Go 模块与编译结果，先生成主程序、虚拟机程序和两个平台的 Worker，再用 Bake 并行打包，复用前一次发布的运行依赖层。发布结束时核对 GHCR 版本标签和提交标签的摘要。在本仓库手动运行时，还会按提交标签拉取两个镜像，用 Compose 启动中心，检查本地节点、内置模板和数据库备份。
