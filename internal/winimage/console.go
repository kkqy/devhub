package winimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// QMP 套接字留在制作目录内。浏览器只使用截图和输入接口。
func qmp(ctx context.Context, dir, cmd string, args any) error {
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", filepath.Join(dir, "console.sock"))
	if err != nil {
		return fmt.Errorf("尚未连接到虚拟机控制台，%w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(12 * time.Second))
	decode := json.NewDecoder(conn)
	encode := json.NewEncoder(conn)
	var hello struct{ QMP json.RawMessage }
	if err := decode.Decode(&hello); err != nil {
		return err
	}
	for _, req := range []map[string]any{{"execute": "qmp_capabilities"}, {"execute": cmd, "arguments": args}} {
		if err := encode.Encode(req); err != nil {
			return err
		}
		for {
			var msg struct {
				Event string
				Error *struct{ Desc string }
			}
			if err := decode.Decode(&msg); err != nil {
				return err
			}
			if msg.Error != nil {
				return errors.New(msg.Error.Desc)
			}
			if msg.Event == "" {
				break
			}
		}
	}
	return nil
}

func Frame(ctx context.Context, dir string) ([]byte, error) {
	if err := qmp(ctx, dir, "screendump", map[string]string{"filename": "screen.png", "format": "png"}); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "screen.png"))
}

type Input struct {
	Type   string `json:"type"`
	Key    string `json:"key"`
	Down   bool   `json:"down"`
	Button string `json:"button"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
}

func Send(ctx context.Context, dir string, in Input) error {
	type event map[string]any
	var events []event
	switch in.Type {
	case "ctrl-alt-del":
		return qmp(ctx, dir, "send-key", event{"keys": []event{{"type": "qcode", "data": "ctrl"}, {"type": "qcode", "data": "alt"}, {"type": "qcode", "data": "delete"}}})
	case "key":
		events = []event{{"type": "key", "data": event{"down": in.Down, "key": event{"type": "qcode", "data": in.Key}}}}
	case "pointer":
		events = []event{
			{"type": "abs", "data": event{"axis": "x", "value": in.X}},
			{"type": "abs", "data": event{"axis": "y", "value": in.Y}},
		}
		if in.Button != "" {
			events = append(events, event{"type": "btn", "data": event{"down": in.Down, "button": in.Button}})
		}
	default:
		return errors.New("不支持的输入类型")
	}
	return qmp(ctx, dir, "input-send-event", event{"events": events})
}
