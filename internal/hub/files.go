package hub

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"devhub/internal/workspace"
)

func (h *Hub) fileTools(s *mcp.Server) {
	type pathInput struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
	}
	type moveInput struct {
		Machine     string `json:"machine"`
		Path        string `json:"path"`
		Destination string `json:"destination" jsonschema:"目标路径，不能与现有文件或目录同名"`
	}
	type diff struct {
		Machine  string            `json:"machine"`
		Path     string            `json:"path"`
		Manifest []workspace.Entry `json:"manifest" jsonschema:"本地文件清单，path 为相对路径，带 size 和 sha256"`
	}
	type syncInput struct {
		Machine string             `json:"machine"`
		Path    string             `json:"path"`
		Files   []workspace.Change `json:"files" jsonschema:"文件用相对路径，正文用 text 或 base64。大项目请用 devhubctl sync"`
	}
	type upload struct {
		Machine    string `json:"machine"`
		Path       string `json:"path"`
		Base64     string `json:"base64"`
		Executable bool   `json:"executable,omitzero"`
	}
	type download struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
		Offset  int64  `json:"offset,omitzero"`
		Limit   int    `json:"limit,omitzero"`
	}
	type artifact struct {
		Machine string   `json:"machine"`
		Path    string   `json:"path" jsonschema:"收集目录"`
		Paths   []string `json:"paths,omitempty" jsonschema:"相对文件或目录列表，默认整个目录"`
		Output  string   `json:"output" jsonschema:"来宾中的新 ZIP 文件路径"`
	}
	tool(s, "file_list", "列出来宾目录中的文件、目录、大小和修改时间。", func(ctx context.Context, in pathInput) (any, error) {
		return h.invoke(ctx, in.Machine, "file_list", in)
	})
	tool(s, "file_mkdir", "新建来宾目录，包括缺少的上级目录。", func(ctx context.Context, in pathInput) (any, error) {
		return h.invoke(ctx, in.Machine, "file_mkdir", in)
	})
	tool(s, "file_move", "在同一文件系统移动或重命名文件及目录。请先创建目标父目录。", func(ctx context.Context, in moveInput) (any, error) {
		return h.invoke(ctx, in.Machine, "file_move", in)
	})
	tool(s, "file_delete", "永久移除指定来宾文件或空目录，不能递归删除目录。", func(ctx context.Context, in pathInput) (any, error) {
		return h.invoke(ctx, in.Machine, "file_delete", in)
	})
	tool(s, "file_download", "分块读取二进制文件，返回 Base64、next_offset、eof。大文件推荐 devhubctl download。", func(ctx context.Context, in download) (any, error) {
		return h.invoke(ctx, in.Machine, "file_download", in)
	})
	tool(s, "file_upload", "用 Base64 写入一个小型二进制文件，覆盖已有文件。大文件请用 devhubctl upload。", func(ctx context.Context, in upload) (any, error) {
		// 路径由目标系统解析，服务端与 Windows 可能使用不同的目录分隔符。
		return h.invoke(ctx, in.Machine, "file_upload", in)
	})
	tool(s, "workspace_diff", "比较本地清单和来宾项目目录，返回需要同步的文件。", func(ctx context.Context, in diff) (any, error) {
		return h.invoke(ctx, in.Machine, "workspace_diff", in)
	})
	tool(s, "workspace_sync", "批量写入给定的文件，不清除来宾目录中的其他文件。", func(ctx context.Context, in syncInput) (any, error) {
		return h.invoke(ctx, in.Machine, "workspace_sync", in)
	})
	tool(s, "artifact_collect", "在来宾中将一组文件或目录收集到新的 ZIP 文件，再用 file_download 下载。", func(ctx context.Context, in artifact) (any, error) {
		return h.invoke(ctx, in.Machine, "artifact_collect", in)
	})
	tool(s, "worker_info", "查询目标 Worker 版本和操作系统。", func(ctx context.Context, in target) (any, error) { return h.invoke(ctx, in.Machine, "version", in) })
}

func (h *Hub) fileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/machines/{id}/workspace", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		if path == "" {
			send(w, nil, errors.New("请指定同步目录"))
			return
		}
		out := &transferWriter{ResponseWriter: w}
		w.Header().Set("Content-Type", "application/json")
		if err := h.Request(r.Context(), r.PathValue("id"), "sync", path, r.Body, out); err != nil {
			if out.started {
				panic(http.ErrAbortHandler)
			}
			send(w, nil, err)
		}
	})
	mux.HandleFunc("POST /api/machines/{id}/artifacts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="artifacts.zip"`)
		out := &transferWriter{ResponseWriter: w}
		if err := h.Request(r.Context(), r.PathValue("id"), "collect", "", r.Body, out); err != nil {
			if out.started {
				panic(http.ErrAbortHandler)
			}
			w.Header().Del("Content-Disposition")
			send(w, nil, err)
		}
	})
}
