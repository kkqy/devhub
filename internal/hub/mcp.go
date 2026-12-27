package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type envRef struct {
	Environment string `json:"environment" jsonschema:"本次分配的环境 ID"`
}
type target struct {
	Machine string `json:"machine" jsonschema:"使用 环境ID/角色，如 env-123/server"`
}
type commandInput struct {
	FailureShot string `json:"failure_shot,omitempty" jsonschema:"Windows 前台命令失败时保存主屏幕的 PNG 文件路径"`
	Machine     string `json:"machine" jsonschema:"使用 环境ID/角色"`
	Command     string `json:"command" jsonschema:"Linux shell 或 Windows PowerShell 命令"`
	Dir         string `json:"dir,omitempty"`
	Timeout     int    `json:"timeout_seconds,omitzero"`
}
type processInput struct {
	Machine string `json:"machine" jsonschema:"使用 环境ID/角色"`
	ID      string `json:"id" jsonschema:"process_start 返回的进程 ID"`
	Offset  int64  `json:"offset,omitzero"`
}

func tool[I any](s *mcp.Server, name, desc string, handler func(context.Context, I) (any, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc}, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		out, err := handler(ctx, in)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, problem(err), nil
		}
		return nil, out, nil
	})
}

func (h *Hub) invoke(ctx context.Context, ref, op string, in any) (any, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = h.Request(ctx, ref, op, "", bytes.NewReader(data), &out)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out.Bytes()), nil
}

func (h *Hub) mcpHandler() http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "devhub", Version: "0.2.0"}, nil)
	type empty struct{}
	type diskQuery struct {
		Node string `json:"node,omitempty" jsonschema:"宿主机名称，默认查询中心节点 local"`
	}
	tool(s, "vm_images", "列出指定宿主机的 qcow2 基盘。自动制作的 Windows 基盘使用 uefi 固件。", func(ctx context.Context, in diskQuery) (any, error) {
		if in.Node != "" && in.Node != localNode {
			n := h.node(in.Node)
			if n == nil {
				return nil, errors.New("未配置指定的宿主机")
			}
			h.metrics.RLock()
			status := n.status
			h.metrics.RUnlock()
			if status.Issue != "" {
				return nil, errors.New(status.Issue)
			}
			if status.Updated.IsZero() {
				return nil, errors.New("等待节点首次上报")
			}
			return map[string]any{"images": append([]ImageFile{}, status.Disks...)}, nil
		}
		list := visibleImages(actor(ctx), h.imageList())
		if list.Error != "" {
			return nil, errors.New(list.Error)
		}
		return map[string]any{"images": list.Disks}, nil
	})
	tool(s, "env_templates", "列出可申请的环境模板和机器角色。", func(ctx context.Context, _ empty) (any, error) {
		return map[string]any{"templates": h.templateView(actor(ctx))}, nil
	})
	tool(s, "env_list", "列出当前 DevHub 环境，可在重连后找回已有环境。", func(ctx context.Context, in empty) (any, error) {
		envs, err := readRows[Environment](h.db, "SELECT body FROM environments ORDER BY rowid DESC")
		u := actor(ctx)
		envs = slices.DeleteFunc(envs, func(e Environment) bool { return !u.sees(e) })
		for i, e := range envs {
			e.Node = cmp.Or(e.Node, localNode)
			envs[i] = u.environmentView(e)
		}
		return map[string]any{"environments": envs}, err
	})
	tool(s, "env_acquire", "为任务申请一套独占环境。返回环境 ID 后用 env_status 等待 active 和机器就绪。", func(ctx context.Context, in Create) (any, error) { return h.acquire(ctx, in, "MCP") })
	tool(s, "env_status", "查看环境和机器状态。使用 环境ID/角色 指定机器。虚拟机需等到 health 为 healthy 才能操作桌面。", func(ctx context.Context, in envRef) (any, error) {
		e, err := h.permitted(ctx, in.Environment, false)
		if err != nil {
			return nil, err
		}
		// Agent 常轮询单套环境，只请求它所在的节点。
		machines := map[string]Instance{}
		result := map[string]any{"environment": actor(ctx).environmentView(e), "machines": machines, "engine_error": ""}
		n := h.node(e.Node)
		if n == nil {
			result["engine_error"] = "原宿主机未配置"
			return result, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		instances, err := n.List(ctx)
		if err != nil {
			result["engine_error"] = err.Error()
			return result, nil
		}
		h.metrics.RLock()
		defer h.metrics.RUnlock()
		for _, m := range instances {
			if a, ok := owner(m, e); ok {
				m.Node = e.Node
				m.Sample = n.samples[m.ID]
				m.describe(a)
				machines[e.ID+"/"+m.Role] = m
			}
		}
		return result, nil
	})
	for op, description := range map[string]string{"stop": "停止全部机器并保留数据", "start": "启动环境中已停止的机器", "cancel": "取消正在排队或创建的环境", "retry": "重新申请创建失败或已取消且没有残留资源的环境", "release": "销毁这套环境及任务数据，随后可用 env_list 确认释放。", "reset": "按当前配置重建环境，丢弃所有修改。"} {
		tool(s, "env_"+op, description, func(ctx context.Context, in envRef) (any, error) {
			return h.modify(ctx, in.Environment, op, "MCP", nil)
		})
	}
	type add struct {
		Environment string `json:"environment"`
		Spec        Spec   `json:"spec"`
	}
	tool(s, "machine_add", "向独占环境追加容器或虚拟机。", func(ctx context.Context, in add) (any, error) {
		return h.modify(ctx, in.Environment, "add", "MCP", &in.Spec)
	})
	type action struct {
		Machine string `json:"machine"`
		Action  string `json:"action" jsonschema:"start、stop、restart、pause、unpause 或 delete"`
	}
	tool(s, "machine_action", "对指定机器提交操作，使用 env_status 查看结果。", func(ctx context.Context, in action) (any, error) {
		err := h.Act(ctx, in.Machine, in.Action, "MCP")
		return map[string]bool{"accepted": err == nil}, err
	})
	type logs struct {
		Machine string `json:"machine"`
		Lines   int    `json:"lines,omitzero"`
	}
	tool(s, "log_read", "获取指定机器的运行日志，默认最后 100 行。", func(ctx context.Context, in logs) (any, error) {
		data, err := h.Logs(ctx, in.Machine, cmp.Or(in.Lines, 100))
		return map[string]string{"logs": data}, err
	})
	for op, desc := range map[string]string{"exec": "执行前台命令，默认等待 30 秒，可用 timeout_seconds 延长。检查 exit_code。最多返回前 1 MiB，truncated 表示有截断，完整输出请重定向到文件或用 process_start。", "process_start": "启动后台进程，返回可读取输出和停止的 ID。"} {
		tool(s, op, desc, func(ctx context.Context, in commandInput) (any, error) { return h.invoke(ctx, in.Machine, op, in) })
	}
	for op, desc := range map[string]string{"process_read": "按字节偏移量读取进程输出和运行状态。", "process_stop": "停止本机器上已启动的进程树。"} {
		tool(s, op, desc, func(ctx context.Context, in processInput) (any, error) { return h.invoke(ctx, in.Machine, op, in) })
	}
	type file struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
		Offset  int64  `json:"offset,omitzero"`
	}
	tool(s, "file_read", "从字节偏移量读取远端文本文件，最多 64 KiB。", func(ctx context.Context, in file) (any, error) { return h.invoke(ctx, in.Machine, "file_read", in) })
	type writeFile struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
		Text    string `json:"text"`
	}
	tool(s, "file_write", "写入远端 UTF-8 文本，替换已有内容。", func(ctx context.Context, in writeFile) (any, error) {
		err := h.Request(ctx, in.Machine, "upload", in.Path, strings.NewReader(in.Text), io.Discard)
		return map[string]any{"bytes": len(in.Text)}, err
	})
	type waitInput struct {
		Machine  string `json:"machine"`
		Path     string `json:"path"`
		Contains string `json:"contains"`
		Timeout  int    `json:"timeout_seconds,omitzero"`
	}
	tool(s, "log_wait", "在目标机器上等待日志文件出现指定文字，默认等待 30 秒。", func(ctx context.Context, in waitInput) (any, error) { return h.invoke(ctx, in.Machine, "log_wait", in) })
	type check struct {
		Machine string `json:"machine"`
		Address string `json:"address" jsonschema:"服务地址和端口，如 server:9000"`
	}
	tool(s, "network_check", "从指定机器检查服务 TCP 连接。", func(ctx context.Context, in check) (any, error) {
		return h.invoke(ctx, in.Machine, "network_check", in)
	})
	mcp.AddTool(s, &mcp.Tool{Name: "screenshot", Description: "截取指定 Windows 主屏幕，返回 PNG。"}, func(ctx context.Context, _ *mcp.CallToolRequest, in target) (*mcp.CallToolResult, any, error) {
		var b bytes.Buffer
		err := h.Request(ctx, in.Machine, "screenshot", "", nil, &b)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, problem(err), nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: b.Bytes()}}}, nil, nil
	})
	type mouse struct {
		Machine string `json:"machine"`
		Action  string `json:"action" jsonschema:"move、click、double、right、down、up、drag 或 wheel"`
		X       int    `json:"x"`
		Y       int    `json:"y"`
		ToX     int    `json:"to_x,omitzero"`
		ToY     int    `json:"to_y,omitzero"`
		Button  string `json:"button,omitempty"`
		Delta   int    `json:"delta,omitzero" jsonschema:"滚轮格数，向上为正"`
	}
	tool(s, "mouse", "在 Windows 主屏截图的像素坐标执行鼠标操作。", func(ctx context.Context, in mouse) (any, error) {
		if !slices.Contains([]string{"move", "click", "double", "right", "down", "up", "drag", "wheel"}, in.Action) {
			return nil, errors.New("不支持该鼠标操作")
		}
		return h.invoke(ctx, in.Machine, "mouse", in)
	})
	type keys struct {
		Machine string   `json:"machine"`
		Keys    []string `json:"keys" jsonschema:"按顺序组合，如 Ctrl 和 A"`
	}
	tool(s, "keyboard", "向 Windows 窗口发送组合键。", func(ctx context.Context, in keys) (any, error) { return h.invoke(ctx, in.Machine, "keyboard", in) })
	type typing struct {
		Machine string `json:"machine"`
		Text    string `json:"text"`
	}
	tool(s, "type_text", "在 Windows 前台控件输入 Unicode 文本。", func(ctx context.Context, in typing) (any, error) { return h.invoke(ctx, in.Machine, "type_text", in) })
	h.workflowTools(s)
	h.snapshotTools(s)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}
