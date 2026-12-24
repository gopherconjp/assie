package claude

import (
	"slices"
	"strings"
	"testing"
)

func TestArgsNoTools(t *testing.T) {
	args := Args(Request{Model: "haiku", System: "s", Schema: []byte(`{}`), NoTools: true})
	joined := strings.Join(args, " ")
	for _, want := range []string{"--tools  --strict-mcp-config", "--setting-sources ", "--json-schema {}", "--no-session-persistence", "--model haiku"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
}

func TestArgsAgent(t *testing.T) {
	args := Args(Request{Model: "opus", AppendSystem: "p", AllowedTools: []string{"Read", "Bash(gh *)"}, Resume: "abc", Persist: true})
	if slices.Contains(args, "--tools") || slices.Contains(args, "--no-session-persistence") {
		t.Errorf("agent must keep tools and session: %v", args)
	}
	if i := slices.Index(args, "--allowed-tools"); i < 0 || args[i+1] != "Read,Bash(gh *)" {
		t.Errorf("allowed tools: %v", args)
	}
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != "abc" {
		t.Errorf("resume: %v", args)
	}
}

func TestParse(t *testing.T) {
	res, err := Parse([]byte(`{"result":"ok","structured_output":{"a":1},"session_id":"s","is_error":false,"subtype":"success"}`))
	if err != nil || res.Text != "ok" || string(res.Structured) != `{"a":1}` || res.SessionID != "s" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if _, err := Parse([]byte(`{"result":"limit","is_error":true,"subtype":"error_max_turns"}`)); err == nil {
		t.Fatal("want error")
	}
	res, err = Parse([]byte(`{"result":"x","structured_output":null}`))
	if err != nil || res.Structured != nil {
		t.Fatalf("null structured: %+v %v", res, err)
	}
}

func TestParseContextUsed(t *testing.T) {
	res, err := Parse([]byte(`{"result":"x","usage":{"iterations":[{"input_tokens":1,"cache_read_input_tokens":9,"cache_creation_input_tokens":0},{"input_tokens":10,"cache_read_input_tokens":80000,"cache_creation_input_tokens":19990}]},"modelUsage":{"claude-haiku":{"contextWindow":200000},"claude-opus":{"contextWindow":1000000}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.ContextUsed != 0.1 {
		t.Errorf("context used=%v", res.ContextUsed)
	}
}

func TestArgsPermissionTool(t *testing.T) {
	args := Args(Request{MCPConfig: `{"mcpServers":{}}`, PermissionTool: "mcp__x__approve"})
	if i := slices.Index(args, "--mcp-config"); i < 0 || args[i+1] != `{"mcpServers":{}}` {
		t.Errorf("mcp config: %v", args)
	}
	if i := slices.Index(args, "--permission-prompt-tool"); i < 0 || args[i+1] != "mcp__x__approve" {
		t.Errorf("prompt tool: %v", args)
	}
}

func TestArgsDisallowedTools(t *testing.T) {
	args := Args(Request{DisallowedTools: []string{"Read(//a/**)", "Edit(//a/**)"}})
	if i := slices.Index(args, "--disallowed-tools"); i < 0 || args[i+1] != "Read(//a/**),Edit(//a/**)" {
		t.Errorf("disallowed tools: %v", args)
	}
}

func TestArgsLimitedTools(t *testing.T) {
	args := Args(Request{Tools: []string{"Read", "Bash"}, NoSettings: true, Persist: true})
	if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != "Read,Bash" {
		t.Errorf("tools: %v", args)
	}
	if i := slices.Index(args, "--setting-sources"); i < 0 || args[i+1] != "" {
		t.Errorf("setting sources: %v", args)
	}
	if slices.Contains(args, "--strict-mcp-config") {
		t.Errorf("MCP servers must stay so the owner can allow them: %v", args)
	}
	if args := Args(Request{}); slices.Contains(args, "--setting-sources") {
		t.Errorf("settings must be read by default: %v", args)
	}
}

func TestConfigDir(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for env, want := range map[string]string{"": "/home/u/.claude", "/etc/claude": "/etc/claude"} {
		t.Setenv("CLAUDE_CONFIG_DIR", env)
		if got, err := ConfigDir(); got != want || err != nil {
			t.Errorf("%q: dir=%q err=%v", env, got, err)
		}
	}
}
