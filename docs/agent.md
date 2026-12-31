# 用 MCP 完成一次联调

在客户端配置 Streamable HTTP 地址 `http://127.0.0.1:8080/mcp`，远程部署时换成反向代理的地址。让管理员在「系统设置 → 访问管理」为当前 Agent 新建独立的项目账号，复制创建后显示的令牌。每次请求携带 `Authorization: Bearer <项目访问令牌>`。Web 和 MCP 使用同一套环境记录。

以下 JSON 是传给对应工具的参数。将示例中的 `env-abc` 替换为本次分配返回的 `id`。每个任务只申请一次，重连或继续测试时复用原 ID。

## 1. 申请与等待

调用 `env_templates`，参数为 `{}`。用 `host_resources` 查看节点可分配内存 `available_mib` 和虚拟机配额 `max_vms`。可分配内存已扣除系统预留量 `reserve_mib`。当 `host.memory_pressure` 达到节点的 `pressure_percent` 时，该节点的新任务会等待压力回落。

需要虚拟机时，用 `vm_images` 查询 qcow2 基盘。传 `{}` 查询中心节点，传 `{"node":"lab-b"}` 查询其他节点。自动制作的 Windows 基盘使用 `uefi`，查询结果不含账号密码、未完成的磁盘或安装 ISO。

默认 `desktop` 模板需要 `windows.qcow2`。缺盘时 `env_acquire` 会直接报出文件名，请管理员通过 [镜像中心](virtual-machines.md) 制作。等待基盘出现在列表后再申请，MCP 不代用户确认许可或下载系统。

```json
{"name":"订单客户端联调","template":"desktop","project":"shop","task_id":"order-165","lease_minutes":120}
```

项目账号可以省略 `project`。同一账号、项目和 `task_id` 重复申请会找回同一环境，包括排队中、已过期或创建失败的记录。想改变配置请用新的任务编号。两个并行任务不要共用编号。`node` 留空自动选择宿主机，整套环境部署在同一台机器上。

只做 Linux 测试时将 `desktop` 换为 `linux`。若希望直接使用带 Python 的镜像，也可以给 `env_acquire` 传自定义机器列表。`template`、`machines` 和 `snapshot` 三选一。

```json
{
  "name": "接口回归",
  "machines": [
    {"role": "server", "kind": "container", "image": "python:3-slim", "cpu": 1, "memory": 1024},
    {"role": "cache", "kind": "container", "image": "redis:7-alpine", "cpu": 1, "memory": 512, "native": true, "ready": "cache:6379"}
  ]
}
```

调用 `env_wait` 等待全部机器和模板里的 TCP 检测通过。下面的 `desktop` 还要求 Windows 能截屏。省略 `timeout_seconds` 会立即返回一次检查结果。等待超时不会自动撤销任务。

```json
{"environment":"env-abc","timeout_seconds":90,"desktop":true}
```

收到 `ready: true` 后，用 `env_status` 获取实例 ID、当前 IP 和 `ports`。若 `ready` 为假，查看 `phase`、`code` 与 `reason`。新建请求遇到资源不足会进入 `queued`，通过 `env_status` 的 `environment.queue_reason` 查看原因。`env_cancel` 可取消排队或首次创建。`env_retry` 可重试没有遗留资源的已取消或失败任务。上述单环境工具都接受以下参数。

```json
{"environment":"env-abc"}
```

检查 `environment.phase` 是否为 `active`，再确认 `machines["env-abc/server"]` 的 `state` 为 `running`。使用 Worker 的机器还要等 `health` 变为 `healthy`。`native: true` 的服务使用镜像自身的运行方式，可通过客户端的 `network_check` 验证服务端口。如果 `phase` 为 `failed`，读取 `environment.problem`，并检查 `engine_error` 和运行日志。

## 2. 传入待测文件

项目已在开发机上时，在本地运行 [devhubctl](../README.md#接入-agent)。它通过 HTTP 直传数据，适合项目目录、压缩包或大文件。`DEVHUB_URL` 填服务根地址，开发机的环境变量 `DEVHUB_TOKEN` 填分配给这个 Agent 的项目令牌。

```sh
export DEVHUB_URL=http://127.0.0.1:8080
devhubctl -exclude 'dist,build,*.pem' diff env-abc/server . /workspace
devhubctl -exclude 'dist,build,*.pem' sync env-abc/server . /workspace
devhubctl upload env-abc/client ./dist/client.exe 'C:\Test\client.exe'
devhubctl download env-abc/client 'C:\Test\report.json' ./report.json
devhubctl collect env-abc/server /workspace ./results.zip logs reports/junit.xml
```

`diff` 和 `sync` 用 SHA-256 比较普通文件，跳过符号链接和默认排除项，额外的 `-exclude` 模式按文件名或相对路径匹配。先预览差异，确认没有密钥。只写新增和变更文件，远端独有文件会保留。下载和打包时要用尚不存在的本地文件名。`collect` 省略相对路径时收集指定目录的所有普通文件。

只有 MCP 时可以用 `workspace_diff` 传 `machine`、`path` 与 `manifest`，每项包含相对路径 `path`、字节数 `size`、`sha256` 和可选的 `executable`。用 `workspace_sync` 传需要更新的文件。二进制传 `base64`，纯文本传 `text`。同步目录内的相对路径统一使用 `/`。

```json
{"machine":"env-abc/server","path":"/workspace","files":[{"path":"run.sh","text":"#!/bin/sh\necho ok\n","executable":true},{"path":"inputs/a.bin","base64":"AAEC"}]}
```

用 `file_write` 传 UTF-8 文本。目标目录不存在时会创建，写入同名文件会覆盖原内容。

```json
{"machine":"env-abc/server","path":"/workspace/config.json","text":"{\"port\":9000}"}
```

二进制文件可从 Web 机器详情上传、下载，或调用同一服务的 HTTP API。下面的 `SERVER_ID` 和 `CLIENT_ID` 是 `env_status` 中对应机器的完整 `id`，不能直接填角色名。重置后重新查询。

```sh
export HUB=http://127.0.0.1:8080
export SERVER_ID=替换成服务端实例ID
export CLIENT_ID=替换成桌面实例ID
# 在当前终端将 DEVHUB_TOKEN 设为项目账号的访问令牌
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  --upload-file ./server "$HUB/api/machines/$SERVER_ID/file?path=%2Fworkspace%2Fserver"
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  --upload-file ./client.exe "$HUB/api/machines/$CLIENT_ID/file?path=C%3A%5CTest%5Cclient.exe"
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  "$HUB/api/machines/$CLIENT_ID/screenshot" -o desktop.png
```

下载任意文件使用 `GET /api/machines/{id}/file?path=…`，文件路径应做 URL 编码。仅需 JSON、源码和日志片段时可直接使用 MCP 文本工具。

## 3. 运行 Linux 服务并连接 Windows

`exec` 在 Linux 使用 `/bin/sh -c`，在 Windows 使用 PowerShell。返回 `exit_code` 和合并的 `output`。最多保留前 1 MiB，超出时返回 `truncated: true`。需要完整记录时可提前将输出重定向到文件，或用 `process_start` 和 `process_read`。默认等待 30 秒。软件模拟的 Windows 刚启动时，PowerShell 可能需要几分钟，可以在参数中加入 `"timeout_seconds": 300`。读写文本优先用 `file_read` 和 `file_write`，无需启动命令行。

先按项目需要给上传的程序添加执行权限。

```json
{"machine":"env-abc/server","command":"chmod +x /workspace/server"}
```

用 `process_start` 启动常驻服务，记下返回的进程 `id`。将命令行参数换成实际项目的启动参数。跨机器访问时服务需监听任务网络接口，例如 `0.0.0.0:9000`。

```json
{"machine":"env-abc/server","dir":"/workspace","command":"./server --listen 0.0.0.0:9000 > server.log 2>&1"}
```

用 `log_wait` 等待应用日志。把 `listening` 换成项目实际打印的启动标志。

```json
{"machine":"env-abc/server","path":"/workspace/server.log","contains":"listening","timeout_seconds":45}
```

从 `env_status` 取 `server` 的当前 `ip`。假设是 `172.21.0.2`，调用 `network_check` 从 Windows 验证 TCP 连通性。

```json
{"machine":"env-abc/client","address":"172.21.0.2:9000"}
```

在 Windows 用 `process_start` 启动客户端。将 `--server` 参数换成项目实际使用的连接方式。如果程序需要接收 Linux 的回调，可在虚拟机配置中加入 `ports: [9001]`，服务端通过 `client:9001` 连接。

```json
{"machine":"env-abc/client","dir":"C:\\Test","command":"& .\\client.exe --server http://172.21.0.2:9000"}
```

用 `screenshot` 获取主屏幕 PNG，再根据截图操作目标控件。以下各行分别是四种工具的调用参数。

| 工具 | 参数示例 |
| --- | --- |
| `screenshot` | `{"machine":"env-abc/client"}` |
| `mouse` | `{"machine":"env-abc/client","action":"click","x":330,"y":260}` |
| `keyboard` | `{"machine":"env-abc/client","keys":["Ctrl","A"]}` |
| `type_text` | `{"machine":"env-abc/client","text":"测试订单"}` |

鼠标支持 `move`、`click`、`double`、`right`、`down`、`up`、`drag` 和 `wheel`。拖动时起点为 `x`、`y`，终点为 `to_x`、`to_y`。滚轮 `delta` 按格计，正数向上。键盘支持字母、数字、F1–F12、方向键、Ctrl、Alt、Shift、Win、Enter、Tab、Esc、Home、End、Space、Backspace 和 Delete。每次关键操作后可重新截图验证结果。

## 4. 操作桌面并保留失败现场

先调用 `worker_info` 查询版本和平台。桌面工具需要在 Windows 登录用户的会话内运行。带有旧版 Worker 的基盘需要升级后才能使用新增工具。以下示例都针对 `env-abc/client`，表中每组参数还需加 `"machine":"env-abc/client"`。

| 目的 | 工具 | 其他参数 |
| --- | --- | --- |
| 按标题片段等窗口 | `window` | `{"action":"wait","title":"订单","timeout_seconds":30}` |
| 枚举窗口 | `window` | `{"action":"list"}` |
| 激活窗口 | `window` | `{"action":"activate","handle":1234}` |
| 移动并缩放 | `window` | `{"action":"move","handle":1234,"x":30,"y":50,"width":800,"height":600}` |
| 枚举控件 | `ui` | `{"action":"list","handle":1234,"limit":50}` |
| 填写输入框 | `ui` | `{"action":"set_value","handle":1234,"automation_id":"amount","text":"25"}` |
| 点击按钮 | `ui` | `{"action":"invoke","handle":1234,"name":"确认","control_type":"Button"}` |
| 写入剪贴板 | `clipboard` | `{"action":"set","text":"测试订单"}`，读取用 `get` |
| 切换主屏分辨率 | `display` | `{"action":"set","width":1280,"height":720}`，查询用 `get` |
| 保存主屏 PNG | `screenshot_save` | `{"path":"C:\\Test\\results\\step-1.png"}` |

用 `window` 返回的实际句柄替换 `1234`。`ui` 还支持 `focus`、`select`、`toggle`，取决于控件支持的 UI Automation 模式。操作前应通过名称、类型或自动化 ID 唯一定位。自绘界面可改用截图与键鼠。有人在 Web 接管时，桌面操作会返回 `desktop_busy`，归还桌面后再继续。Web 录屏保存到浏览器的下载目录。

用 `exec_batch` 按顺序执行测试，默认遇到错误或非零退出码就停止，`continue_on_error: true` 可继续收集后续结果。下面的 Windows 命令在返回非零退出码时尝试保存截图，请用未占用的文件名。检查 `results` 中每一步的 `exit_code`、`failure_shot` 或 `screenshot_error`。

```json
{"commands":[{"machine":"env-abc/server","command":"cat /workspace/server.log"},{"machine":"env-abc/client","command":"& C:\\Test\\checks.ps1","failure_shot":"C:\\Test\\results\\failure.png"}]}
```

## 5. 取回结果，保留或释放资源

使用 `artifact_collect` 在来宾中生成 ZIP 包。可省略 `paths` 收集整个目录。通过 `file_download` 或 `devhubctl download` 取回。

```json
{"machine":"env-abc/client","path":"C:\\Test","paths":["results","report.json"],"output":"C:\\Test\\order-165.zip"}
```

| 工具 | 用法 |
| --- | --- |
| `log_read` | 传 `machine` 和可选 `lines`，读取容器标准输出或 QEMU 日志，一次最多显示 1 MiB |
| `file_list` | 传 `machine` 和目录 `path`，查看文件大小和修改时间 |
| `file_mkdir` | 传 `machine`、`path`，按需新建上级目录 |
| `file_move` | 传 `machine`、原路径 `path` 和新路径 `destination`，在同一文件系统内移动或改名，目标路径需尚未占用 |
| `file_delete` | 传 `machine`、`path`，永久移除一个文件或空目录，不做递归删除 |
| `file_upload` | 传 `machine`、`path`、`base64` 和可选的 `executable`，写入小型二进制文件 |
| `file_download` | 用 `machine`、`path`、`offset` 和 `limit` 分块读取 Base64，按 `next_offset` 继续直到 `eof`。默认 256 KiB，最大 1 MiB |
| `machine_usage` | 传 `machine`，查看 CPU、内存、流量、近期趋势和 Docker 可写层大小 |
| `file_read` | 传 `machine`、`path` 和可选字节 `offset`，每次最多 64 KiB，后续用 `next_offset` |
| `process_read` | 传 `machine`、进程 `id` 和可选 `offset`，查看输出和 `finished`，结束后有 `exit_code` |
| `process_stop` | 传 `machine` 和进程 `id` 停止进程树。重启机器会清空 Worker 内的进程记录 |
| `machine_add` | 传 `environment` 和单个 `spec`，字段与 `machines` 中的一台机器相同 |
| `machine_action` | 传 `machine` 和 `action`，支持 `start`、`stop`、`pause`、`unpause`、`restart`、`delete` |
| `env_reset` | 传 `environment`，清除本次全部测试数据并重建环境，等待新机器就绪 |
| `env_release` | 传 `environment`，删除本环境的资源和数据 |
| `env_list` | 参数为 `{}`，找回任务 ID 或确认已释放 |

创建、追加、机器操作、重置和释放是异步的。收到响应表示请求已接收，可通过 `env_status` 检查结果。释放后通过 `env_list` 确认目标 ID 消失。默认租约是 480 分钟。到期只停机，测试数据保留。用 `env_renew` 传 `{"environment":"env-abc","minutes":120}` 从现在起续租，传 `pinned: true` 固定，传 `pinned: false` 取消固定。续租不会启动已停止的机器。`env_stop` 和 `env_start` 可整套启停。

### 复现与回滚

1. 用 `env_stop` 停止整套环境，等待 `env_status` 显示所有机器已停止。
2. 调用 `snapshot_create` 并传 `{"environment":"env-abc","name":"登录后"}`。用 `snapshot_list` 等待快照的 `stage` 变为 `ready`。
3. 需要保留原环境时，用 `env_acquire` 传 `{"name":"复现副本","snapshot":"snap-替换为快照ID","task_id":"repro-165"}`。副本只能在快照所在节点创建，使用新网络，恢复的机器不重复执行初始化脚本。
4. 仅当可以清除原环境中的改动时，使用 `snapshot_restore` 并传 `{"snapshot":"snap-替换为快照ID"}`。恢复后原环境会启动，重新读取机器 ID 和 IP。`snapshot_delete` 只允许删除没有被环境引用的快照。

工具报错时读取 `code` 和 `error`。`environment_busy`、`desktop_busy` 适合等待后重试。`timeout` 表示调用超时，检查日志和窗口状态后再决定是否延长等待。`cancelled` 表示调用已取消。`insufficient_resources` 可先查看节点容量。`environment_not_found`、`machine_not_found` 时核对环境和机器 ID。`machine_stopped` 需要先开机，`worker_unavailable` 表示该机器使用原生启动方式。`forbidden` 需要核对账号范围。命令正常调用但测试失败时仍以 `exit_code` 为准。
