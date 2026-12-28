package ai

import (
	"context"
	"encoding/json"
)

type Request struct {
	Model        string
	System       string
	AppendSystem string
	Prompt       string
	Schema       json.RawMessage
	Resume       string
	Persist      bool
	Live         *Live
	Rights
	Sources
	Process
}

type Rights struct {
	NoTools         bool
	Tools           []string
	AllowedTools    []string
	DisallowedTools []string
	PermissionMode  string
	PermissionTool  string
}

type Sources struct {
	NoSettings    bool
	Settings      string
	MCPConfig     string
	OnlyMCPConfig bool
	PluginDir     string
}

type Process struct {
	Dir     string
	Env     []string
	KeepEnv []string
	Wrap    []string
}

type Result struct {
	Text        string
	Structured  json.RawMessage
	SessionID   string
	ContextUsed float64
	Models      []string
}

type Model struct {
	Value       string `json:"value"`
	Resolved    string `json:"resolvedModel"`
	Name        string `json:"displayName"`
	Description string `json:"description"`
}

type Runner interface {
	Run(ctx context.Context, req Request) (Result, error)
	Models(ctx context.Context, dir string) ([]Model, error)
}
