package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/clip"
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
	Env             []string
	Wrap            []string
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

type CLI struct {
	Bin string
}

var noTools = []string{"--tools", "", "--strict-mcp-config", "--setting-sources", ""}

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
		args = append(args, noTools...)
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
	argv, err := c.argv(req)
	if err != nil {
		return Result{}, err
	}
	stdout, exit := c.exec(ctx, req.Dir, req.Env, req.Prompt, argv)
	res, parseErr := Parse(stdout)
	if exit != nil && parseErr != nil {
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

func (c CLI) argv(req Request) ([]string, error) {
	if len(req.Wrap) == 0 {
		return append([]string{c.Bin}, Args(req)...), nil
	}
	bin, err := exec.LookPath(c.Bin)
	if err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	return slices.Concat(req.Wrap, []string{bin}, Args(req)), nil
}

func (c CLI) exec(ctx context.Context, dir string, env []string, stdin string, argv []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 10 * time.Second
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("claude: %w: %s", err, clip.CutAndMark(stderr.String(), 500, "…"))
	}
	return stdout.Bytes(), nil
}

const initializeRequest = `{"type":"control_request","request_id":"models","request":{"subtype":"initialize"}}` + "\n"

func (c CLI) Models(ctx context.Context, dir string) ([]Model, error) {
	argv := append([]string{c.Bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence"}, noTools...)
	stdout, err := c.exec(ctx, dir, nil, initializeRequest, argv)
	if err != nil {
		return nil, err
	}
	for line := range bytes.Lines(stdout) {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Models []Model `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(line, &m) == nil && m.Type == "control_response" && len(m.Response.Response.Models) > 0 {
			return m.Response.Response.Models, nil
		}
	}
	return nil, errors.New("claude: 応答にモデルの一覧がありません")
}

var errUnparsed = errors.New("claude: parse output")

func Parse(b []byte) (Result, error) {
	var o output
	if err := json.Unmarshal(bytes.TrimSpace(b), &o); err != nil {
		return Result{}, fmt.Errorf("%w: %w", errUnparsed, err)
	}
	res := Result{Text: o.Result, SessionID: o.SessionID, ContextUsed: o.contextUsed(), Models: slices.Sorted(maps.Keys(o.ModelUsage))}
	if len(o.StructuredOutput) > 0 && string(o.StructuredOutput) != "null" {
		res.Structured = o.StructuredOutput
	}
	if o.IsError {
		return res, errors.New("claude: " + o.Subtype + ": " + clip.CutAndMark(cmp.Or(o.Result, strings.Join(o.Errors, "; ")), 500, "…"))
	}
	return res, nil
}
