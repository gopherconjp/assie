package permission

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gopherconjp/assie/internal/pkg/mcp"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const (
	ServerName = "assie"
	ToolName   = "approve"
	MCPCommand = "permission-mcp"
	SocketFlag = "socket"
	FromFlag   = "from"
	TurnFlag   = "turn"
)

const PromptTool = "mcp__" + ServerName + "__" + ToolName

type Request struct {
	ToolName string          `json:"tool_name"`
	Input    json.RawMessage `json:"input"`
	From     string          `json:"from,omitempty"`
	Turn     string          `json:"turn,omitempty"`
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

func MCPServer(bin, path, from, turn string) mcp.ServerCommand {
	return mcp.ServerCommand{Command: bin, Args: []string{MCPCommand, "--" + SocketFlag, path, "--" + FromFlag, from, "--" + TurnFlag, turn}}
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

func ServeMCP(ctx context.Context, in io.Reader, out io.Writer, path, from, turn string) error {
	return mcp.Serve(ctx, in, out, newServer(path, from, turn))
}

func newServer(path, from, turn string) *sdk.Server {
	server := sdk.NewServer(&sdk.Implementation{Name: ServerName, Version: "1"}, nil)
	sdk.AddTool(server, &sdk.Tool{
		Name:        ToolName,
		Description: "道具を使う許可を、オーナーか依頼した人に尋ねる",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"tool_name":{"type":"string"},"input":{"type":"object"}},"required":["tool_name","input"]}`),
	}, func(ctx context.Context, _ *sdk.CallToolRequest, req Request) (*sdk.CallToolResult, any, error) {
		req.From, req.Turn = from, turn
		text, err := json.Marshal(ask(ctx, path, req))
		if err != nil {
			return nil, nil, fmt.Errorf("encode the decision: %w", err)
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(text)}}}, nil, nil
	})
	return server
}

func ask(ctx context.Context, path string, req Request) response {
	res, err := socket.Call[Request, response](ctx, path, req)
	if err != nil {
		return response{Behavior: "deny", Message: "許可を確認できませんでした: " + err.Error()}
	}
	return res
}
