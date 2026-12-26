package permission

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"

	"github.com/gopherconjp/assie/internal/pkg/mcp"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const (
	ServerName = "assie"
	ToolName   = "approve"
	MCPCommand = "permission-mcp"
	SocketFlag = "socket"
	FromFlag   = "from"
)

const PromptTool = "mcp__" + ServerName + "__" + ToolName

type Request struct {
	ToolName string          `json:"tool_name"`
	Input    json.RawMessage `json:"input"`
	From     string          `json:"from,omitempty"`
}

type Decision struct {
	Allow   bool
	Message string
}

type Asker interface {
	AskPermission(ctx context.Context, req Request) (Decision, error)
}

type response struct {
	Behavior     string          `json:"behavior"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
	Message      string          `json:"message,omitempty"`
}

func responseFor(req Request, d Decision) response {
	if d.Allow {
		return response{Behavior: "allow", UpdatedInput: req.Input}
	}
	msg := d.Message
	if msg == "" {
		msg = "オーナーが許可しませんでした"
	}
	return response{Behavior: "deny", Message: msg}
}

func MCPServer(bin, path, from string) mcp.ServerCommand {
	return mcp.ServerCommand{Command: bin, Args: []string{MCPCommand, "--" + SocketFlag, path, "--" + FromFlag, from}}
}

func Serve(ctx context.Context, l *socket.Listener, asker Asker, log *slog.Logger) error {
	return socket.Serve(ctx, l, func(conn net.Conn) error { return handle(ctx, conn, asker) }, log)
}

func handle(ctx context.Context, conn net.Conn, asker Asker) error {
	var req Request
	r := bufio.NewReader(conn)
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, r)
		cancel()
	}()
	d, err := asker.AskPermission(ctx, req)
	if err != nil {
		d = Decision{Message: "確認できませんでした: " + err.Error()}
	}
	if err := json.NewEncoder(conn).Encode(responseFor(req, d)); err != nil {
		return fmt.Errorf("send the decision: %w", err)
	}
	return nil
}

func ServeMCP(ctx context.Context, in io.Reader, out io.Writer, path, from string) error {
	return mcp.Serve(ctx, in, out, ServerName, mcp.Tool{
		Name:        ToolName,
		Description: "道具を使う許可をオーナーに尋ねる",
		InputSchema: mcp.Object(map[string]any{
			"tool_name": map[string]any{"type": "string"},
			"input":     map[string]any{"type": "object"},
		}, "tool_name", "input"),
		Call: func(ctx context.Context, arguments json.RawMessage) (string, error) {
			return askOwner(ctx, path, from, arguments)
		},
	})
}

func askOwner(ctx context.Context, path, from string, arguments json.RawMessage) (string, error) {
	res := response{Behavior: "deny", Message: "権限の確認を読めませんでした"}
	var req Request
	if err := json.Unmarshal(arguments, &req); err == nil {
		req.From = from
		if r, err := socket.Call[Request, response](ctx, path, req); err != nil {
			res.Message = "オーナーに確認できませんでした: " + err.Error()
		} else {
			res = r
		}
	}
	text, err := json.Marshal(res)
	return string(text), err
}
