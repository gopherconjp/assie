package approval

import (
	"context"
	"encoding/json"
)

const (
	MCPServer  = "assie"
	MCPCommand = "permission-mcp"
	SocketFlag = "socket"
	Tool       = "approve"
)

type Request struct {
	ToolName string          `json:"tool_name"`
	Input    json.RawMessage `json:"input"`
	From     string          `json:"-"`
	Turn     string          `json:"turn,omitempty"`
}

type Decision struct {
	Allow   bool
	Message string
}

type Asker interface {
	AskPermission(ctx context.Context, req Request) (Decision, error)
}
