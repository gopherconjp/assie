package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
)

type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Call        func(ctx context.Context, arguments json.RawMessage) (string, error)
}

func Config(servers map[string]ServerCommand) string {
	b, _ := json.Marshal(map[string]map[string]ServerCommand{"mcpServers": servers}) //nolint:errchkjson
	return string(b)
}

type ServerCommand struct {
	Args    []string          `json:"args"`
	Command string            `json:"command"`
	Env     map[string]string `json:"env,omitempty"`
}

func ToolName(server, tool string) string {
	return "mcp__" + server + "__" + tool
}

func Object(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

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

func Serve(ctx context.Context, in io.Reader, out io.Writer, name string, tools ...Tool) error {
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m rpc
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			continue
		}
		if len(m.ID) == 0 {
			continue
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
				"serverInfo":      map[string]any{"name": name, "version": "1"},
			}
		case "ping":
			res.Result = map[string]any{}
		case "tools/list":
			res.Result = map[string]any{"tools": list(tools)}
		case "tools/call":
			res.Result = call(ctx, tools, m.Params)
		default:
			res.Error = &rpcError{Code: -32601, Message: "method not found: " + m.Method}
		}
		if err := enc.Encode(res); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read: %w", err)
	}
	return nil
}

func list(tools []Tool) []any {
	views := make([]any, len(tools))
	for i, t := range tools {
		views[i] = map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema}
	}
	return views
}

func call(ctx context.Context, tools []Tool, params json.RawMessage) map[string]any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return result("", fmt.Errorf("呼び出しを読めませんでした: %w", err))
	}
	for _, t := range tools {
		if t.Name == p.Name {
			return result(t.Call(ctx, p.Arguments))
		}
	}
	return result("", fmt.Errorf("知らない道具です: %q", p.Name))
}

func result(text string, err error) map[string]any {
	if err != nil {
		text = err.Error()
	}
	res := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	if err != nil {
		res["isError"] = true
	}
	return res
}
