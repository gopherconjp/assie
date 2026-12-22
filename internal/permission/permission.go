// Package permission は claude -p の権限の確認を、常駐プロセス経由でオーナーに尋ねる。
//
// claude は --permission-prompt-tool に渡した MCP の道具を、許可されていない道具を使う前に呼ぶ。
// その MCP サーバー（ServeMCP、discord-agent permission-mcp として子プロセスで動く）は、
// 常駐プロセスが開いている unix socket（Listen）に問い合わせ、オーナーの答えを claude に返す。
package permission

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
)

// ServerName と ToolName は claude に渡す MCP サーバーと道具の名前。
const (
	ServerName = "discordagent"
	ToolName   = "approve"
)

// PromptTool は --permission-prompt-tool に渡す道具の名前。
const PromptTool = "mcp__" + ServerName + "__" + ToolName

// Request は claude が権限の確認で渡す内容。
type Request struct {
	ToolName string          `json:"tool_name"`
	Input    json.RawMessage `json:"input"`
}

// Decision はオーナーの答え。
type Decision struct {
	Allow   bool
	Message string
}

// Asker はオーナーに尋ねる口。答えが出るか ctx が終わるまで待つ。
type Asker interface {
	AskPermission(ctx context.Context, req Request) (Decision, error)
}

// response は claude が期待する返事の形。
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

// MCPConfig は --mcp-config に渡す JSON。bin は discord-agent の実行ファイル、socket は Listen のパス。
func MCPConfig(bin, socket string) string {
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		ServerName: map[string]any{"command": bin, "args": []string{"permission-mcp", "-socket", socket}},
	}})
	return string(b)
}

// Listen は socket で権限の問い合わせを受け、asker に尋ねて返す。ctx が終わるまで戻らない。
// 問い合わせ1件ごとに接続を1本使い、claude 側が切れたら（時間切れなど）尋ねるのをやめる。
func Listen(ctx context.Context, socket string, asker Asker, log *slog.Logger) error {
	_ = os.Remove(socket)
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("listen %s: %w", socket, err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = ln.Close()
		return fmt.Errorf("chmod %s: %w", socket, err)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}
		go func() {
			if err := handle(ctx, conn, asker); err != nil {
				log.Warn("permission request", "err", err)
			}
		}()
	}
}

func handle(ctx context.Context, conn net.Conn, asker Asker) error {
	defer func() { _ = conn.Close() }()
	var req Request
	r := bufio.NewReader(conn)
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	// 相手が切れたら尋ねるのをやめる。返事は1行だけなので、読み込みが戻るのは切れたときだけ。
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
	return json.NewEncoder(conn).Encode(responseFor(req, d))
}

// ask は socket に1件問い合わせる。
func ask(ctx context.Context, socket string, req Request) (response, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return response{}, fmt.Errorf("dial %s: %w", socket, err)
	}
	defer func() { _ = conn.Close() }()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return response{}, fmt.Errorf("send: %w", err)
	}
	var res response
	if err := json.NewDecoder(conn).Decode(&res); err != nil {
		return response{}, fmt.Errorf("receive: %w", err)
	}
	return res, nil
}

// rpc は JSON-RPC 2.0 のメッセージ。
type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeMCP は stdio の MCP サーバーとして動き、道具 approve の呼び出しを socket に問い合わせる。
// 道具はこれ1つだけで、claude からは権限の確認にしか使われない。
func ServeMCP(ctx context.Context, in io.Reader, out io.Writer, socket string) error {
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m rpc
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			continue
		}
		if len(m.ID) == 0 {
			continue // 通知には返さない
		}
		res := rpc{JSONRPC: "2.0", ID: m.ID}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			res.Result = map[string]any{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": ServerName, "version": "1"},
			}
		case "ping":
			res.Result = map[string]any{}
		case "tools/list":
			res.Result = map[string]any{"tools": []any{map[string]any{
				"name":        ToolName,
				"description": "道具を使う許可をオーナーに尋ねる",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tool_name": map[string]any{"type": "string"},
						"input":     map[string]any{"type": "object"},
					},
					"required": []string{"tool_name", "input"},
				},
			}}}
		case "tools/call":
			res.Result = callTool(ctx, socket, m.Params)
		default:
			res.Error = &rpcError{Code: -32601, Message: "method not found: " + m.Method}
		}
		if err := enc.Encode(res); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read: %w", err)
	}
	return nil
}

func callTool(ctx context.Context, socket string, params json.RawMessage) map[string]any {
	var p struct {
		Arguments Request `json:"arguments"`
	}
	res := response{Behavior: "deny", Message: "権限の確認を読めませんでした"}
	if err := json.Unmarshal(params, &p); err == nil {
		if r, err := ask(ctx, socket, p.Arguments); err != nil {
			res.Message = "オーナーに確認できませんでした: " + err.Error()
		} else {
			res = r
		}
	}
	text, _ := json.Marshal(res)
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}}
}
