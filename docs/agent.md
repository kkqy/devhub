# 用 MCP 完成一次联调

在客户端配置 Streamable HTTP 地址 `http://127.0.0.1:8080/mcp`，远程部署时换成反向代理的地址。若启用共享令牌，随请求发送 `Authorization: Bearer <令牌>`。Web 和 MCP 使用同一套环境记录。

以下 JSON 是传给对应工具的参数。将示例中的 `env-abc` 替换为本次分配返回的 `id`。每个任务只申请一次，重连或继续测试时复用原 ID。

## 1. 申请与等待

调用 `env_templates`，参数为 `{}`。需要虚拟机时，先调用 `vm_images`，同样传 `{}`。返回的 `images` 只含已发布的 qcow2 基盘。自动制作的 Windows 基盘使用 `uefi`，查询结果不含账号密码、未完成的磁盘或安装 ISO。

默认 `desktop` 模板需要 `windows.qcow2`。缺盘时 `env_acquire` 会直接报出文件名，请管理员通过 [镜像中心](virtual-machines.md) 制作。等待基盘出现在列表后再申请，MCP 不代用户确认许可或下载系统。

```json
{"name":"订单客户端联调","template":"desktop"}
```

只做 Linux 测试时将 `desktop` 换为 `linux`。若希望直接使用带 Python 的镜像，也可以给 `env_acquire` 传自定义机器列表。`template` 和 `machines` 二选一。

```json
{
  "name": "接口回归",
  "machines": [
    {"role": "server", "kind": "container", "image": "python:3-slim", "cpu": 1, "memory": 1024},
    {"role": "cache", "kind": "container", "image": "redis:7-alpine", "cpu": 1, "memory": 512, "native": true}
  ]
}
```

调用 `env_status` 轮询状态。

```json
{"environment":"env-abc"}
```

检查 `environment.phase` 是否为 `active`，再确认 `machines["env-abc/server"]` 的 `state` 为 `running`。使用 Worker 的机器还要等 `health` 变为 `healthy`。`native: true` 的服务使用镜像自身的运行方式，可通过客户端的 `network_check` 验证服务端口。如果 `phase` 为 `failed`，读取 `environment.problem`，并检查 `engine_error` 和运行日志。

## 2. 传入待测文件

用 `file_write` 传 UTF-8 文本。目标目录不存在时会创建，写入同名文件会覆盖原内容。

```json
{"machine":"env-abc/server","path":"/workspace/config.json","text":"{\"port\":9000}"}
```

二进制文件可从 Web 机器详情上传、下载，或调用同一服务的 HTTP API。下面的 `SERVER_ID` 和 `CLIENT_ID` 是 `env_status` 中对应机器的完整 `id`，不能直接填角色名。重置后重新查询。

```sh
export HUB=http://127.0.0.1:8080
export SERVER_ID=替换成服务端实例ID
export CLIENT_ID=替换成桌面实例ID
# 在当前终端设置 DEVHUB_TOKEN，未启用令牌时可省略 -H 参数
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  --upload-file ./server "$HUB/api/machines/$SERVER_ID/file?path=%2Fworkspace%2Fserver"
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  --upload-file ./client.exe "$HUB/api/machines/$CLIENT_ID/file?path=C%3A%5CTest%5Cclient.exe"
curl -fS -H "Authorization: Bearer $DEVHUB_TOKEN" \
  "$HUB/api/machines/$CLIENT_ID/screenshot" -o desktop.png
```

下载任意文件使用 `GET /api/machines/{id}/file?path=…`，文件路径应做 URL 编码。仅需 JSON、源码和日志片段时可直接使用 MCP 文本工具。

## 3. 运行 Linux 服务并连接 Windows

`exec` 在 Linux 使用 `/bin/sh -c`，在 Windows 使用 PowerShell。返回 `exit_code` 和合并的 `output`。默认等待 30 秒。软件模拟的 Windows 刚启动时，PowerShell 可能需要几分钟，可以在参数中加入 `"timeout_seconds": 300`。读写文本优先用 `file_read` 和 `file_write`，无需启动命令行。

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

鼠标支持 `move`、`click`、`double` 和 `right`。键盘支持字母、数字、F1–F12、方向键、Ctrl、Alt、Shift、Win、Enter、Tab、Esc、Home、End、Space、Backspace 和 Delete。每次关键操作后可重新截图验证结果。

## 4. 取回结果，释放资源

| 工具 | 用法 |
| --- | --- |
| `log_read` | 传 `machine` 和可选 `lines`，读取容器标准输出或 QEMU 日志 |
| `file_read` | 传 `machine`、`path` 和可选字节 `offset`，每次最多 64 KiB，后续用 `next_offset` |
| `process_read` | 传 `machine`、进程 `id` 和可选 `offset`，查看输出和 `finished`，结束后有 `exit_code` |
| `process_stop` | 传 `machine` 和进程 `id` 停止进程树。重启机器会清空 Worker 内的进程记录 |
| `machine_add` | 传 `environment` 和单个 `spec`，字段与 `machines` 中的一台机器相同 |
| `machine_action` | 传 `machine` 和 `action`，支持 `start`、`stop`、`pause`、`unpause`、`restart`、`delete` |
| `env_reset` | 传 `environment`，清除本次全部测试数据并重建环境，等待新机器就绪 |
| `env_release` | 传 `environment`，删除本环境的资源和数据 |
| `env_list` | 参数为 `{}`，找回任务 ID 或确认已释放 |

创建、追加、机器操作、重置和释放是异步的。收到响应表示请求已接收，可通过 `env_status` 检查结果。释放后通过 `env_list` 确认目标 ID 消失。需要留现场就保留环境 ID，测试数据不会按时间自动回收。
