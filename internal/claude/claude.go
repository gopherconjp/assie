// Package claude は claude CLI（`claude -p`）を呼び出す。
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Request は1回の呼び出し。
type Request struct {
	Model  string
	System string
	// AppendSystem は既定の system prompt を残して末尾に足す（本体用）。System と同時には使わない。
	AppendSystem string
	Prompt       string
	// Schema があれば構造化出力を求める。
	Schema json.RawMessage
	// NoTools は組み込みの道具も MCP も渡さない（外部の本文を読む読み手・内省役用）。
	NoTools        bool
	AllowedTools   []string
	PermissionMode string
	// Resume は続ける会話の session ID。
	Resume string
	// Persist が false なら会話をディスクに残さない。
	Persist bool
	Dir     string
}

// Result は呼び出しの結果。
type Result struct {
	Text       string
	Structured json.RawMessage
	SessionID  string
	CostUSD    float64
}

// Runner は claude を呼び出すもの。テストでは偽物に差し替える。
type Runner interface {
	Run(ctx context.Context, req Request) (Result, error)
}

// CLI は claude コマンドを子プロセスで動かす Runner。
type CLI struct {
	Bin string
}

// Args は req に対応する claude の引数を組み立てる。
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
		// 外部の本文を読む呼び出しは、道具・MCP・設定由来の hooks を一切持たせない。
		args = append(args, "--tools", "", "--strict-mcp-config", "--setting-sources", "")
	}
	if len(req.AllowedTools) > 0 {
		args = append(args, "--allowed-tools", strings.Join(req.AllowedTools, ","))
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
	return args
}

type output struct {
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	SessionID        string          `json:"session_id"`
	IsError          bool            `json:"is_error"`
	Subtype          string          `json:"subtype"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
}

// Run は claude を1回動かし、JSON の結果を読む。
func (c CLI) Run(ctx context.Context, req Request) (Result, error) {
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, Args(req)...)
	cmd.Dir = req.Dir
	// 殺したあと、子プロセスが出力をつかんだままでも待ち続けない。外すと、時間切れが効かず本体が止まる。
	cmd.WaitDelay = 10 * time.Second
	// プロンプトは引数でなく stdin で渡す（長さの上限と ps への露出を避ける）。
	cmd.Stdin = strings.NewReader(req.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	res, parseErr := Parse(stdout.Bytes())
	if runErr != nil && parseErr != nil {
		return Result{}, fmt.Errorf("claude: %w: %s", runErr, truncate(stderr.String(), 500))
	}
	if parseErr != nil {
		return Result{}, parseErr
	}
	return res, nil
}

// Parse は `--output-format json` の出力を読む。
func Parse(b []byte) (Result, error) {
	var o output
	if err := json.Unmarshal(bytes.TrimSpace(b), &o); err != nil {
		return Result{}, fmt.Errorf("claude: parse output: %w", err)
	}
	res := Result{Text: o.Result, SessionID: o.SessionID, CostUSD: o.TotalCostUSD}
	if len(o.StructuredOutput) > 0 && string(o.StructuredOutput) != "null" {
		res.Structured = o.StructuredOutput
	}
	if o.IsError {
		return res, errors.New("claude: " + o.Subtype + ": " + truncate(o.Result, 500))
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
