package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
)

const (
	tooLong  = `{"type":"result","is_error":true,"subtype":"success","num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"api_error":"prompt_too_long","result":"Prompt is too long"}`
	lostLine = `{"type":"result","is_error":true,"subtype":"error_during_execution","num_turns":0,"errors":["No conversation found with session ID: x"]}`
)

func TestArgs(t *testing.T) {
	t.Parallel()
	t.Run("no tools", func(t *testing.T) {
		t.Parallel()
		args := Args(ai.Request{Model: "haiku", System: "s", Schema: []byte(`{}`), NoTools: true})
		joined := strings.Join(args, " ")
		for _, want := range []string{"--tools  --strict-mcp-config", "--setting-sources ", "--json-schema {}", "--no-session-persistence", "--model haiku"} {
			if !strings.Contains(joined, want) {
				t.Errorf("args %q missing %q", joined, want)
			}
		}
	})

	for _, c := range []struct {
		name   string
		req    ai.Request
		flags  map[string]string
		absent []string
	}{
		{"agent", ai.Request{Model: "opus", AppendSystem: "p", AllowedTools: []string{"Read", "Bash(gh *)"}, Resume: "abc", Persist: true}, map[string]string{"--allowed-tools": "Read,Bash(gh *)", "--resume": "abc"}, []string{"--tools", "--no-session-persistence"}},
		{"permission tool", ai.Request{MCPConfig: `{"mcpServers":{}}`, PermissionTool: "mcp__x__approve"}, map[string]string{"--mcp-config": `{"mcpServers":{}}`, "--permission-prompt-tool": "mcp__x__approve"}, nil},
		{"disallowed tools", ai.Request{DisallowedTools: []string{"Read(//a/**)", "Edit(//a/**)"}}, map[string]string{"--disallowed-tools": "Read(//a/**),Edit(//a/**)"}, nil},
		{"limited tools keep MCP servers", ai.Request{Tools: []string{"Read", "Bash"}, NoSettings: true, Settings: "{}", Persist: true}, map[string]string{"--tools": "Read,Bash", "--setting-sources": "", "--settings": "{}"}, []string{"--strict-mcp-config"}},
		{"settings are read by default", ai.Request{}, nil, []string{"--setting-sources"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			args := Args(c.req)
			for flag, want := range c.flags {
				if i := slices.Index(args, flag); i < 0 || args[i+1] != want {
					t.Errorf("%s must be %q: %q", flag, want, args)
				}
			}
			for _, flag := range c.absent {
				if slices.Contains(args, flag) {
					t.Errorf("%s must be absent: %q", flag, args)
				}
			}
		})
	}

	t.Run("in full", func(t *testing.T) {
		t.Parallel()
		if got, want := Args(ai.Request{Persist: true}), []string{"-p", "--output-format", "json"}; !slices.Equal(got, want) {
			t.Errorf("empty request: %q", got)
		}
		got := Args(ai.Request{Model: "m", System: "sys", AppendSystem: "app", Schema: []byte("{}"), NoTools: true, AllowedTools: []string{"A", "B"}, DisallowedTools: []string{"C", "D"}, PermissionMode: "plan", Resume: "r", MCPConfig: "mcp", PermissionTool: "tool"})
		want := []string{"-p", "--output-format", "json", "--model", "m", "--system-prompt", "sys", "--append-system-prompt", "app", "--json-schema", "{}", "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--allowed-tools", "A,B", "--disallowed-tools", "C,D", "--permission-mode", "plan", "--resume", "r", "--no-session-persistence", "--mcp-config", "mcp", "--permission-prompt-tool", "tool"}
		if !slices.Equal(got, want) {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	})
}

func TestParse(t *testing.T) {
	t.Parallel()
	t.Run("result", func(t *testing.T) {
		t.Parallel()
		res, err := Parse([]byte(`{"result":"ok","structured_output":{"a":1},"session_id":"s","is_error":false,"subtype":"success"}`))
		if err != nil || res.Text != "ok" || string(res.Structured) != `{"a":1}` || res.SessionID != "s" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if _, err = Parse([]byte(`{"result":"limit","is_error":true,"subtype":"error_max_turns"}`)); err == nil {
			t.Fatal("want error")
		}
		res, err = Parse([]byte(`{"result":"x","structured_output":null}`))
		if err != nil || res.Structured != nil {
			t.Fatalf("null structured: %+v %v", res, err)
		}
	})

	t.Run("context used", func(t *testing.T) {
		t.Parallel()
		res, err := Parse([]byte(`{"result":"x","usage":{"iterations":[{"input_tokens":1,"cache_read_input_tokens":9,"cache_creation_input_tokens":0},{"input_tokens":10,"cache_read_input_tokens":80000,"cache_creation_input_tokens":19990}]},"modelUsage":{"claude-haiku":{"contextWindow":200000},"claude-opus":{"contextWindow":1000000}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if res.ContextUsed != 0.1 {
			t.Errorf("context used=%v", res.ContextUsed)
		}
	})

	t.Run("context used needs window and usage", func(t *testing.T) {
		t.Parallel()
		for _, in := range []string{
			`{"usage":{"iterations":[{"input_tokens":1}]}}`,
			`{"modelUsage":{"m":{"contextWindow":100}}}`,
		} {
			if res, err := Parse([]byte(in)); err != nil || res.ContextUsed != 0 {
				t.Errorf("%s: %+v %v", in, res, err)
			}
		}
	})

	t.Run("tells which models ran", func(t *testing.T) {
		t.Parallel()
		res, err := Parse([]byte(`{"result":"ok","modelUsage":{"b":{},"a":{}}}`))
		if err != nil || !slices.Equal(res.Models, []string{"a", "b"}) {
			t.Errorf("models=%q err=%v", res.Models, err)
		}
	})

	t.Run("errors", func(t *testing.T) {
		t.Parallel()
		res, err := Parse([]byte(`{"result":"` + strings.Repeat("あ", 501) + `","is_error":true,"subtype":"error_max_turns","session_id":"s"}`))
		if err == nil || err.Error() != "claude: error_max_turns: "+strings.Repeat("あ", 500)+"…" || res.SessionID != "s" {
			t.Errorf("res=%+v err=%v", res, err)
		}
		if _, err := Parse([]byte("not json")); err == nil || !strings.Contains(err.Error(), "parse output") {
			t.Errorf("err=%v", err)
		}
	})
}

func stub(t *testing.T, script string) CLI {
	t.Helper()
	p := filepath.Join(t.TempDir(), "claude")
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return CLI{Bin: p}
}

//nolint:tparallel
func TestCLI_Run(t *testing.T) {
	t.Run("passes prompt, dir and args", func(t *testing.T) {
		t.Parallel()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cli := stub(t, `out=$(dirname "$0"); cat > "$out/prompt"; pwd -P > "$out/dir"; echo "$@" > "$out/args"; echo '{"result":"ok","session_id":"s"}'`)
		res, err := cli.Run(t.Context(), ai.Request{Prompt: "お願い", Dir: dir, Model: "opus"})
		if err != nil || res.Text != "ok" || res.SessionID != "s" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		for name, want := range map[string]string{"prompt": "お願い", "dir": dir, "args": "--model opus"} {
			if b, err := os.ReadFile(filepath.Join(filepath.Dir(cli.Bin), name)); err != nil || !strings.Contains(string(b), want) {
				t.Errorf("%s=%q err=%v", name, b, err)
			}
		}
	})

	t.Run("adds env", func(t *testing.T) {
		t.Setenv("ASSIE_TEST_KEPT", "kept")
		t.Setenv("ASSIE_TEST_REPLACED", "old")
		cli := stub(t, `cat > /dev/null; echo "{\"result\":\"$ASSIE_TEST_KEPT $ASSIE_TEST_REPLACED\"}"`)
		res, err := cli.Run(t.Context(), ai.Request{Dir: t.TempDir(), Env: []string{"ASSIE_TEST_REPLACED=new"}})
		if err != nil || res.Text != "kept new" {
			t.Errorf("res=%+v err=%v", res, err)
		}
	})

	t.Run("wraps the command", func(t *testing.T) {
		t.Parallel()
		cli := stub(t, `cat >/dev/null; echo "{\"result\":\"$WRAPPED $*\"}"`)
		res, err := cli.Run(t.Context(), ai.Request{Dir: t.TempDir(), Model: "opus", Wrap: []string{"/usr/bin/env", "WRAPPED=yes"}})
		if err != nil || !strings.HasPrefix(res.Text, "yes -p") || !strings.Contains(res.Text, "--model opus") {
			t.Errorf("res=%+v err=%v", res, err)
		}
		if res, err := (CLI{Bin: "./claude"}).Run(t.Context(), ai.Request{Dir: filepath.Dir(cli.Bin), Wrap: []string{"/usr/bin/env", "WRAPPED=yes"}}); err != nil || !strings.HasPrefix(res.Text, "yes -p") {
			t.Errorf("relative bin: res=%+v err=%v", res, err)
		}
		if _, err := (CLI{Bin: "no-such-claude"}).Run(t.Context(), ai.Request{Dir: t.TempDir(), Wrap: []string{"/usr/bin/env"}}); err == nil || !strings.Contains(err.Error(), "no-such-claude") {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("keeps the result of a non-zero exit", func(t *testing.T) {
		t.Parallel()
		res, err := stub(t, `cat >/dev/null; echo '{"result":"ok"}'; exit 1`).Run(t.Context(), ai.Request{Dir: t.TempDir()})
		if err != nil || res.Text != "ok" {
			t.Errorf("res=%+v err=%v", res, err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, script, want string
		}{
			{"crash shows stderr", `cat >/dev/null; echo "not logged in" >&2; exit 3`, "exit status 3: not logged in"},
			{"reported error wins over exit status", `cat >/dev/null; echo '{"is_error":true,"subtype":"success","result":"Not logged in · Please run /login"}'; exit 1`, "claude: success: Not logged in · Please run /login"},
			{"reported errors without a result", `cat >/dev/null; echo '{"is_error":true,"subtype":"error_during_execution","errors":["a","b"]}'; exit 1`, "claude: error_during_execution: a; b"},
			{"stderr is kept next to a reported error", `cat >/dev/null; echo '{"is_error":true,"subtype":"error_during_execution"}'; echo "the reason" >&2; exit 1`, "exit status 1: the reason"},
			{"reported error wins over silence", `cat >/dev/null; echo '{"is_error":true,"subtype":"limit","result":"wait"}'`, "claude: limit: wait"},
			{"empty output", `cat >/dev/null`, "parse output"},
		}
		for _, c := range cases {
			res, err := stub(t, c.script).Run(t.Context(), ai.Request{Dir: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), c.want) || res.Text != "" {
				t.Errorf("%s: res=%+v err=%v", c.name, res, err)
			}
		}
	})

	t.Run("cause of a failure", func(t *testing.T) {
		t.Parallel()
		report := func(fields string) string {
			return `cat >/dev/null; echo '{"is_error":true,"subtype":"success","result":"x",` + fields + `}'; exit 1`
		}
		cases := []struct {
			name, script string
			want         ai.Cause
			acted        bool
		}{
			{"conversation is gone", `cat >/dev/null; echo "No conversation found with session ID: x" >&2; exit 1`, ai.CauseConversation, false},
			{"conversation is gone, reported", `cat >/dev/null; echo '` + lostLine + `'; exit 1`, ai.CauseConversation, false},
			{"too long", `cat >/dev/null; echo '` + tooLong + `'; exit 1`, ai.CauseConversation, false},
			{"too large", report(`"num_turns":1,"terminal_reason":"image_error","api_error_status":413,"api_error":"request_too_large"`), ai.CauseConversation, false},
			{"broken tool history", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"api_error":"tool_history_mismatch"`), ai.CauseConversation, false},
			{"too long after a tool", report(`"num_turns":2,"terminal_reason":"prompt_too_long","api_error_status":400,"api_error":"prompt_too_long"`), ai.CauseConversation, true},
			{"usage limit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":429`), ai.CauseElsewhere, false},
			{"overloaded", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":529`), ai.CauseElsewhere, false},
			{"login", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":401`), ai.CauseElsewhere, false},
			{"no connection", report(`"num_turns":1,"terminal_reason":"api_error","api_error":"connection_failed","api_error_status":null`), ai.CauseElsewhere, false},
			{"no credit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"result":"Credit balance is too low"`), ai.CauseElsewhere, false},
			{"monthly limit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"result":"API Error: 400 You have reached your specified API usage limits."`), ai.CauseElsewhere, false},
			{"disabled organization", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"api_error":"org_disabled_credential"`), ai.CauseElsewhere, false},
			{"compaction met an outage", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: 529 Overloaded."`), ai.CauseElsewhere, false},
			{"compaction met the limit", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: Request rejected (429) · wait"`), ai.CauseElsewhere, false},
			{"compaction was refused", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: 400 blocked"`), ai.CauseUnknown, false},
			{"stopped by a signal", `kill -TERM $$`, ai.CauseElsewhere, false},
			{"stopped and exited", `exit 143`, ai.CauseElsewhere, false},
			{"sandbox cannot start claude", `echo "sandbox-exec: execvp() of 'claude' failed: No such file or directory" >&2; exit 71`, ai.CauseElsewhere, false},
			{"bad request", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400`), ai.CauseUnknown, false},
			{"crash", `echo broken >&2; exit 3`, ai.CauseUnknown, false},
			{"crash by a signal", `kill -SEGV $$`, ai.CauseUnknown, false},
			{"no output", `cat >/dev/null`, ai.CauseUnknown, false},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				_, err := stub(t, c.script).Run(t.Context(), ai.Request{Dir: t.TempDir()})
				if f, ok := errors.AsType[ai.RunError](err); !ok || f.Cause != c.want || f.Acted != c.acted {
					t.Errorf("failure=%+v ok=%v err=%v", f, ok, err)
				}
			})
		}
	})

	t.Run("timeout is not the conversation", func(t *testing.T) {
		t.Parallel()
		for name, live := range map[string]*ai.Live{"json": nil, "live": ai.NewLive(500 * time.Millisecond)} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				_, err := stub(t, `exec sleep 30`).Run(ctx, ai.Request{Dir: t.TempDir(), Live: live})
				if f, ok := errors.AsType[ai.RunError](err); !ok || f.Cause != ai.CauseElsewhere {
					t.Errorf("failure=%+v err=%v", f, err)
				}
			})
		}
	})

	t.Run("claude that cannot start is not the conversation", func(t *testing.T) {
		t.Parallel()
		for _, live := range []*ai.Live{nil, ai.NewLive(time.Second)} {
			_, err := CLI{Bin: filepath.Join(t.TempDir(), "none")}.Run(t.Context(), ai.Request{Dir: t.TempDir(), Live: live})
			if f, ok := errors.AsType[ai.RunError](err); !ok || f.Cause != ai.CauseElsewhere || !errors.Is(err, os.ErrNotExist) {
				t.Errorf("failure=%+v err=%v", f, err)
			}
		}
	})
}

func TestCLI_Models(t *testing.T) {
	t.Parallel()
	cli := stub(t, `out=$(dirname "$0"); cat > "$out/stdin"; echo "$@" > "$out/args"
echo 'noise'
echo '{"type":"system"}'
echo '{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"opus","resolvedModel":"claude-opus-9","displayName":"Opus 9","description":"d","overflow":true}]}}}'`)
	got, err := cli.Models(t.Context(), t.TempDir())
	if want := []ai.Model{{Value: "opus", Resolved: "claude-opus-9", Name: "Opus 9", Description: "d"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got=%+v err=%v", got, err)
	}
	for name, want := range map[string]string{"stdin": `"subtype":"initialize"`, "args": "--setting-sources"} {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(cli.Bin), name)); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s=%q err=%v", name, b, err)
		}
	}
	for script, want := range map[string]string{
		`cat >/dev/null; echo broken >&2; exit 2`:                     "exit status 2: broken",
		`cat >/dev/null; echo '{"type":"control_response"}'`:          "モデルの一覧がありません",
		`cat >/dev/null; echo '{"type":"system","response":{"x":1}}'`: "モデルの一覧がありません",
	} {
		if got, err := stub(t, script).Models(t.Context(), t.TempDir()); err == nil || !strings.Contains(err.Error(), want) || got != nil {
			t.Errorf("%s: got=%v err=%v", script, got, err)
		}
	}
}

func Test_environ(t *testing.T) {
	t.Setenv("ASSIE_TEST_SECRET", "x")
	t.Setenv("LANG", "ja_JP.UTF-8")
	if env := environ(ai.Request{Env: []string{"A=1"}}); !slices.Contains(env, "ASSIE_TEST_SECRET=x") || !slices.Contains(env, "A=1") {
		t.Errorf("the environment must be inherited by default: %q", env)
	}
	if env := environ(ai.Request{Env: []string{"A=1"}, KeepEnv: []string{"LANG"}}); len(env) != 2 || !slices.Contains(env, "LANG=ja_JP.UTF-8") || !slices.Contains(env, "A=1") {
		t.Errorf("env=%q", env)
	}
}
