package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestArgsInFull(t *testing.T) {
	if got, want := Args(Request{Persist: true}), []string{"-p", "--output-format", "json"}; !slices.Equal(got, want) {
		t.Errorf("empty request: %q", got)
	}
	got := Args(Request{
		Model: "m", System: "sys", AppendSystem: "app", Schema: []byte("{}"), NoTools: true,
		AllowedTools: []string{"A", "B"}, DisallowedTools: []string{"C", "D"}, PermissionMode: "plan",
		Resume: "r", MCPConfig: "mcp", PermissionTool: "tool",
	})
	want := []string{
		"-p", "--output-format", "json", "--model", "m", "--system-prompt", "sys", "--append-system-prompt", "app",
		"--json-schema", "{}", "--tools", "", "--strict-mcp-config", "--setting-sources", "",
		"--allowed-tools", "A,B", "--disallowed-tools", "C,D", "--permission-mode", "plan", "--resume", "r",
		"--no-session-persistence", "--mcp-config", "mcp", "--permission-prompt-tool", "tool",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	res, err := Parse([]byte(`{"result":"` + strings.Repeat("あ", 501) + `","is_error":true,"subtype":"error_max_turns","session_id":"s"}`))
	if err == nil || err.Error() != "claude: error_max_turns: "+strings.Repeat("あ", 500)+"…" || res.SessionID != "s" {
		t.Errorf("res=%+v err=%v", res, err)
	}
	if _, err := Parse([]byte("not json")); err == nil || !strings.Contains(err.Error(), "parse output") {
		t.Errorf("err=%v", err)
	}
}

func TestContextUsedNeedsWindowAndUsage(t *testing.T) {
	for _, in := range []string{
		`{"usage":{"iterations":[{"input_tokens":1}]}}`,
		`{"modelUsage":{"m":{"contextWindow":100}}}`,
	} {
		if res, err := Parse([]byte(in)); err != nil || res.ContextUsed != 0 {
			t.Errorf("%s: %+v %v", in, res, err)
		}
	}
}

func stub(t *testing.T, script string) CLI {
	t.Helper()
	p := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return CLI{Bin: p}
}

func TestRunPassesPromptDirAndArgs(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cli := stub(t, `out=$(dirname "$0"); cat > "$out/prompt"; pwd -P > "$out/dir"; echo "$@" > "$out/args"; echo '{"result":"ok","session_id":"s"}'`)
	res, err := cli.Run(t.Context(), Request{Prompt: "お願い", Dir: dir, Model: "opus"})
	if err != nil || res.Text != "ok" || res.SessionID != "s" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	for name, want := range map[string]string{"prompt": "お願い", "dir": dir, "args": "--model opus"} {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(cli.Bin), name)); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s=%q err=%v", name, b, err)
		}
	}
}

func TestRunFailures(t *testing.T) {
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
		res, err := stub(t, c.script).Run(t.Context(), Request{Dir: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), c.want) || res.Text != "" {
			t.Errorf("%s: res=%+v err=%v", c.name, res, err)
		}
	}
}

func TestRunKeepsResultOfNonZeroExit(t *testing.T) {
	res, err := stub(t, `cat >/dev/null; echo '{"result":"ok"}'; exit 1`).Run(t.Context(), Request{Dir: t.TempDir()})
	if err != nil || res.Text != "ok" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestModelsAsksWithoutAPrompt(t *testing.T) {
	cli := stub(t, `out=$(dirname "$0"); cat > "$out/stdin"; echo "$@" > "$out/args"
echo 'noise'
echo '{"type":"system"}'
echo '{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"opus","resolvedModel":"claude-opus-9","displayName":"Opus 9","description":"d","overflow":true}]}}}'`)
	got, err := cli.Models(t.Context(), t.TempDir())
	if want := []Model{{Value: "opus", Resolved: "claude-opus-9", Name: "Opus 9", Description: "d"}}; err != nil || !slices.Equal(got, want) {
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

func TestParseTellsWhichModelsRan(t *testing.T) {
	res, err := Parse([]byte(`{"result":"ok","modelUsage":{"b":{},"a":{}}}`))
	if err != nil || !slices.Equal(res.Models, []string{"a", "b"}) {
		t.Errorf("models=%q err=%v", res.Models, err)
	}
}

func TestRunAddsEnv(t *testing.T) {
	t.Setenv("ASSIE_TEST_KEPT", "kept")
	t.Setenv("ASSIE_TEST_REPLACED", "old")
	cli := stub(t, `cat > /dev/null; echo "{\"result\":\"$ASSIE_TEST_KEPT $ASSIE_TEST_REPLACED\"}"`)
	res, err := cli.Run(t.Context(), Request{Dir: t.TempDir(), Env: []string{"ASSIE_TEST_REPLACED=new"}})
	if err != nil || res.Text != "kept new" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}
