package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type Request struct {
	Model           string
	System          string
	AppendSystem    string
	Prompt          string
	Schema          json.RawMessage
	NoTools         bool
	AllowedTools    []string
	DisallowedTools []string
	PermissionMode  string
	Resume          string
	Persist         bool
	Dir             string
	MCPConfig       string
	PermissionTool  string
}

type Result struct {
	Text        string
	Structured  json.RawMessage
	SessionID   string
	ContextUsed float64
}

type Runner interface {
	Run(ctx context.Context, req Request) (Result, error)
}

type CLI struct {
	Bin string
}

func Args(req Request) []string {
	args := []string{"-p", "--output-format", "json"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.System != "" {
		args = append(args, "--system-prompt", req.System)
	}
	if req.AppendSystem != "" {
		args = append(args, "--append-system-prompt", req.AppendSystem)
	}
	if len(req.Schema) > 0 {
		args = append(args, "--json-schema", string(req.Schema))
	}
	if req.NoTools {
		args = append(args, "--tools", "", "--strict-mcp-config", "--setting-sources", "")
	}
	if len(req.AllowedTools) > 0 {
		args = append(args, "--allowed-tools", strings.Join(req.AllowedTools, ","))
	}
	if len(req.DisallowedTools) > 0 {
		args = append(args, "--disallowed-tools", strings.Join(req.DisallowedTools, ","))
	}
	if req.PermissionMode != "" {
		args = append(args, "--permission-mode", req.PermissionMode)
	}
	if req.Resume != "" {
		args = append(args, "--resume", req.Resume)
	}
	if !req.Persist {
		args = append(args, "--no-session-persistence")
	}
	if req.MCPConfig != "" {
		args = append(args, "--mcp-config", req.MCPConfig)
	}
	if req.PermissionTool != "" {
		args = append(args, "--permission-prompt-tool", req.PermissionTool)
	}
	return args
}

type output struct {
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Errors           []string        `json:"errors"`
	SessionID        string          `json:"session_id"`
	IsError          bool            `json:"is_error"`
	Subtype          string          `json:"subtype"`
	Usage            struct {
		Iterations []tokens `json:"iterations"`
	} `json:"usage"`
	ModelUsage map[string]struct {
		ContextWindow int `json:"contextWindow"`
	} `json:"modelUsage"`
}

type tokens struct {
	Input         int `json:"input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
}

func (o output) contextUsed() float64 {
	window := 0
	for _, m := range o.ModelUsage {
		window = max(window, m.ContextWindow)
	}
	if window == 0 || len(o.Usage.Iterations) == 0 {
		return 0
	}
	last := o.Usage.Iterations[len(o.Usage.Iterations)-1]
	return float64(last.Input+last.CacheRead+last.CacheCreation) / float64(window)
}

func (c CLI) Run(ctx context.Context, req Request) (Result, error) {
	cmd := exec.CommandContext(ctx, c.Bin, Args(req)...)
	cmd.Dir = req.Dir
	cmd.WaitDelay = 10 * time.Second
	cmd.Stdin = strings.NewReader(req.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	res, parseErr := Parse(stdout.Bytes())
	if runErr != nil && parseErr != nil {
		exit := fmt.Errorf("claude: %w: %s", runErr, truncate(stderr.String(), 500))
		if errors.Is(parseErr, errUnparsed) {
			return Result{}, exit
		}
		return Result{}, fmt.Errorf("%w（%w）", parseErr, exit)
	}
	if parseErr != nil {
		return Result{}, parseErr
	}
	return res, nil
}

var errUnparsed = errors.New("claude: parse output")

func Parse(b []byte) (Result, error) {
	var o output
	if err := json.Unmarshal(bytes.TrimSpace(b), &o); err != nil {
		return Result{}, fmt.Errorf("%w: %w", errUnparsed, err)
	}
	res := Result{Text: o.Result, SessionID: o.SessionID, ContextUsed: o.contextUsed()}
	if len(o.StructuredOutput) > 0 && string(o.StructuredOutput) != "null" {
		res.Structured = o.StructuredOutput
	}
	if o.IsError {
		return res, errors.New("claude: " + o.Subtype + ": " + truncate(cmp.Or(o.Result, strings.Join(o.Errors, "; ")), 500))
	}
	return res, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
