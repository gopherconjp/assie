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
