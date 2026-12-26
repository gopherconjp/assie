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

	"github.com/gopherconjp/assie/internal/pkg/chars"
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

type CLI struct {
	Bin string
}

var streamJSON = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}

var noTools = []string{"--tools", "", "--strict-mcp-config", "--setting-sources", ""}

func Args(req Request) []string {
	args := []string{"-p", "--output-format", "json"}
	if req.Live != nil {
		args = slices.Concat(streamJSON, []string{"--replay-user-messages"})
	}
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
	if len(req.Tools) > 0 {
		args = append(args, "--tools", strings.Join(req.Tools, ","))
	}
	if req.NoSettings {
		args = append(args, "--setting-sources", "")
	}
	if req.Settings != "" {
		args = append(args, "--settings", req.Settings)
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
	if req.OnlyMCPConfig {
		args = append(args, "--strict-mcp-config")
	}
	if req.PluginDir != "" {
		args = append(args, "--plugin-dir", req.PluginDir)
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
	Turns            int             `json:"num_turns"`
	TerminalReason   string          `json:"terminal_reason"`
	APIError         string          `json:"api_error"`
	APIErrorStatus   int             `json:"api_error_status"`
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
	argv := slices.Concat(req.Wrap, []string{c.Bin}, Args(req))
	var stdout []byte
	var exit error
	if req.Live != nil {
		stdout, exit = c.execLive(ctx, req, argv)
	} else {
		stdout, exit = c.exec(ctx, req.Dir, req.environ(), req.Prompt, argv)
	}
	res, parseErr := Parse(stdout)
	if f, ok := errors.AsType[RunError](parseErr); ok && req.Live != nil && req.Live.acted {
		f.Acted = true
		parseErr = f
	}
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

func (r Request) environ() []string {
	env := os.Environ()
	if r.KeepEnv != nil {
		env = slices.DeleteFunc(env, func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return !slices.Contains(r.KeepEnv, name)
		})
	}
	return append(env, r.Env...)
}

func command(ctx context.Context, argv ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

func commandIn(ctx context.Context, dir string, env, argv []string) (cmd *exec.Cmd, stderr *bytes.Buffer) {
	cmd = command(ctx, argv...)
	cmd.Dir = dir
	cmd.Env = env
	stderr = &bytes.Buffer{}
	cmd.Stderr = stderr
	return cmd, stderr
}

func wrapFailure(err error, stderr *bytes.Buffer) error {
	if err == nil {
		return nil
	}
	return RunError{
		Cause: exitCause(err, stderr.String()),
		Err:   fmt.Errorf("claude: %w: %s", err, chars.CutAndMark(stderr.String(), 500, "…")),
	}
}

func (c CLI) exec(ctx context.Context, dir string, env []string, stdin string, argv []string) ([]byte, error) {
	cmd, stderr := commandIn(ctx, dir, env, argv)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	return stdout.Bytes(), wrapFailure(err, stderr)
}

const initializeRequest = `{"type":"control_request","request_id":"models","request":{"subtype":"initialize"}}` + "\n"

func (c CLI) Models(ctx context.Context, dir string) ([]Model, error) {
	argv := slices.Concat([]string{c.Bin}, streamJSON, []string{"--no-session-persistence"}, noTools)
	stdout, err := c.exec(ctx, dir, os.Environ(), initializeRequest, argv)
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
		return Result{}, RunError{Err: fmt.Errorf("%w: %w", errUnparsed, err)}
	}
	res := Result{Text: o.Result, SessionID: o.SessionID, ContextUsed: o.contextUsed(), Models: slices.Sorted(maps.Keys(o.ModelUsage))}
	if len(o.StructuredOutput) > 0 && string(o.StructuredOutput) != "null" {
		res.Structured = o.StructuredOutput
	}
	if o.IsError {
		return res, RunError{
			Cause: o.cause(),
			Acted: o.Turns > 1,
			Err:   errors.New("claude: " + o.Subtype + ": " + chars.CutAndMark(cmp.Or(o.Result, strings.Join(o.Errors, "; ")), 500, "…")),
		}
	}
	return res, nil
}
