package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type config struct {
	MCPServers map[string]ServerCommand `json:"mcpServers"`
}

func Config(servers map[string]ServerCommand) string {
	b, _ := json.Marshal(config{MCPServers: servers})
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

func Serve(ctx context.Context, in io.Reader, out io.Writer, server *sdk.Server) error {
	if err := server.Run(ctx, &sdk.IOTransport{Reader: io.NopCloser(in), Writer: writeCloser{out}}); err != nil {
		return fmt.Errorf("serve MCP: %w", err)
	}
	return nil
}

type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }
