package ai

import (
	"context"
	"encoding/json"
)

type Request struct { //nolint:structsize // claude コマンドのフラグと並べている
	Model           string
	System          string
	AppendSystem    string
	Prompt          string
	Schema          json.RawMessage
	NoTools         bool
	Tools           []string
	NoSettings      bool
	AllowedTools    []string
	DisallowedTools []string
	PermissionMode  string
	Resume          string
	Persist         bool
	Dir             string
	MCPConfig       string
	OnlyMCPConfig   bool
	PluginDir       string
	PermissionTool  string
	Env             []string
	KeepEnv         []string
	Settings        string
	Wrap            []string
	Live            *Live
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
