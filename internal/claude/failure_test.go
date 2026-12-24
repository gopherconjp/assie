package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const (
	tooLong  = `{"type":"result","is_error":true,"subtype":"success","num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"api_error":"prompt_too_long","result":"Prompt is too long"}`
	lostLine = `{"type":"result","is_error":true,"subtype":"error_during_execution","num_turns":0,"errors":["No conversation found with session ID: x"]}`
)

func TestFailureCause(t *testing.T) {
	report := func(fields string) string {
		return `cat >/dev/null; echo '{"is_error":true,"subtype":"success","result":"x",` + fields + `}'; exit 1`
	}
	cases := []struct {
		name, script string
		want         Cause
		acted        bool
	}{
		{"conversation is gone", `cat >/dev/null; echo "No conversation found with session ID: x" >&2; exit 1`, CauseConversation, false},
		{"conversation is gone, reported", `cat >/dev/null; echo '` + lostLine + `'; exit 1`, CauseConversation, false},
		{"too long", `cat >/dev/null; echo '` + tooLong + `'; exit 1`, CauseConversation, false},
		{"too large", report(`"num_turns":1,"terminal_reason":"image_error","api_error_status":413,"api_error":"request_too_large"`), CauseConversation, false},
		{"broken tool history", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"api_error":"tool_history_mismatch"`), CauseConversation, false},
		{"too long after a tool", report(`"num_turns":2,"terminal_reason":"prompt_too_long","api_error_status":400,"api_error":"prompt_too_long"`), CauseConversation, true},
		{"usage limit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":429`), CauseElsewhere, false},
		{"overloaded", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":529`), CauseElsewhere, false},
		{"login", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":401`), CauseElsewhere, false},
		{"no connection", report(`"num_turns":1,"terminal_reason":"api_error","api_error":"connection_failed","api_error_status":null`), CauseElsewhere, false},
		{"no credit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"result":"Credit balance is too low"`), CauseElsewhere, false},
		{"monthly limit", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"result":"API Error: 400 You have reached your specified API usage limits."`), CauseElsewhere, false},
		{"disabled organization", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400,"api_error":"org_disabled_credential"`), CauseElsewhere, false},
		{"compaction met an outage", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: 529 Overloaded."`), CauseElsewhere, false},
		{"compaction met the limit", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: Request rejected (429) · wait"`), CauseElsewhere, false},
		{"compaction was refused", report(`"num_turns":1,"terminal_reason":"prompt_too_long","api_error_status":400,"result":"Prompt is too long · automatic compaction failed: API Error: 400 blocked"`), CauseUnknown, false},
		{"stopped by a signal", `kill -TERM $$`, CauseElsewhere, false},
		{"stopped and exited", `exit 143`, CauseElsewhere, false},
		{"bad request", report(`"num_turns":1,"terminal_reason":"api_error","api_error_status":400`), CauseUnknown, false},
		{"crash", `echo broken >&2; exit 3`, CauseUnknown, false},
		{"crash by a signal", `kill -SEGV $$`, CauseUnknown, false},
		{"no output", `cat >/dev/null`, CauseUnknown, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := stub(t, c.script).Run(t.Context(), Request{Dir: t.TempDir()})
			if f, ok := errors.AsType[Failure](err); !ok || f.Cause != c.want || f.Acted != c.acted {
				t.Errorf("failure=%+v ok=%v err=%v", f, ok, err)
			}
		})
	}
}

func TestTimeoutIsNotTheConversation(t *testing.T) {
	for name, live := range map[string]*Live{"json": nil, "live": NewLive(500 * time.Millisecond)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := stub(t, `exec sleep 30`).Run(ctx, Request{Dir: t.TempDir(), Live: live})
			if f, ok := errors.AsType[Failure](err); !ok || f.Cause != CauseElsewhere {
				t.Errorf("failure=%+v err=%v", f, err)
			}
		})
	}
}

func TestClaudeThatCannotStartIsNotTheConversation(t *testing.T) {
	for _, live := range []*Live{nil, NewLive(time.Second)} {
		_, err := CLI{Bin: filepath.Join(t.TempDir(), "none")}.Run(t.Context(), Request{Dir: t.TempDir(), Live: live})
		if f, ok := errors.AsType[Failure](err); !ok || f.Cause != CauseElsewhere {
			t.Errorf("failure=%+v err=%v", f, err)
		}
	}
}

func TestLiveStopsAtABrokenConversation(t *testing.T) {
	const tool = `echo '{"type":"assistant","parent_tool_use_id":null,"message":{"content":[{"type":"tool_use","name":"Bash"}]}}'`
	cases := []struct {
		name, script string
		acted        bool
		want         []string
	}{
		{"at once", `echo '` + tooLong + `'; exec sleep 30`, false, nil},
		{"after a tool", tool + `; echo '` + tooLong + `'; exec sleep 30`, true, nil},
		{"after a result", `result 始めた; echo '` + tooLong + `'; exec sleep 30`, true, []string{"result 始めた <nil> true"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := NewLive(20 * time.Second)
			got := record(l)
			l.Push("7", "まだ渡っていない")
			start := time.Now()
			_, _, err := runLive(t, c.script, l)
			if f, ok := errors.AsType[Failure](err); !ok || f.Cause != CauseConversation || f.Acted != c.acted {
				t.Errorf("failure=%+v err=%v", f, err)
			}
			if !slices.Equal(*got, c.want) {
				t.Errorf("got=%q", *got)
			}
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("took %s", d)
			}
		})
	}
}

func TestBrokenLiveConversationLetsClaudeCleanUp(t *testing.T) {
	l := NewLive(20 * time.Second)
	_, cli, err := runLive(t, `trap 'echo done > "$(dirname "$0")/cleaned"; exit 143' TERM; echo '`+tooLong+`'; while :; do sleep 0.1; done`, l)
	if err == nil {
		t.Error("want error")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cli.Bin), "cleaned")); err != nil {
		t.Error(err)
	}
}
