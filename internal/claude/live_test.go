package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const scriptHead = `echo "$@" > "$(dirname "$0")/args"
uuid() { printf %s "$1" | sed 's/.*"uuid":"\([^"]*\)".*/\1/'; }
taken() { echo "{\"type\":\"user\",\"isReplay\":true,\"uuid\":\"$(uuid "$1")\"}"; }
text() { echo "{\"type\":\"assistant\",\"parent_tool_use_id\":$2,\"message\":{\"content\":[{\"type\":\"thinking\"},{\"type\":\"text\",\"text\":\"$1\"}]}}"; }
result() { echo "{\"type\":\"result\",\"result\":\"$1\",\"session_id\":\"s\"}"; }
echo noise
read -r first; taken "$first"
`

func record(l *Live) *[]string {
	var got []string
	l.OnTaken = func(id string) { got = append(got, "taken "+id) }
	l.OnText = func(text string) { got = append(got, "text "+text) }
	l.OnResult = func(res Result, err error, more bool) {
		got = append(got, fmt.Sprintf("result %s %v %t", res.Text, err, more))
	}
	return &got
}

func runLive(t *testing.T, script string, l *Live) (Result, CLI, error) {
	t.Helper()
	cli := stub(t, scriptHead+script)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res, err := cli.Run(ctx, Request{Prompt: "お願い", Dir: t.TempDir(), Live: l})
	return res, cli, err
}

func TestLiveHandsOverMessagesDuringTheRun(t *testing.T) {
	l := NewLive(20 * time.Second)
	got := record(l)
	l.OnText = func(text string) {
		*got = append(*got, "text "+text)
		if text == "作業中" && !l.Push("7", "質問\n二行目") {
			t.Error("must accept a message during the run")
		}
	}
	res, cli, err := runLive(t, `text 作業中 null; text サブ '"tool"'
read -r second; printf %s "$second" > "$(dirname "$0")/second"; taken "$second"; text 答え null; result 完了; cat >/dev/null`, l)
	if err != nil || res.Text != "完了" || res.SessionID != "s" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if want := []string{"text 作業中", "taken 7", "text 答え", "result 完了 <nil> false"}; !slices.Equal(*got, want) {
		t.Errorf("got %q", *got)
	}
	if l.Push("8", "x") {
		t.Error("must refuse messages after the run")
	}
	for name, want := range map[string]string{
		"args":   "-p --input-format stream-json --output-format stream-json --verbose --replay-user-messages",
		"second": `"content":"質問\n二行目"`,
	} {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(cli.Bin), name)); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s=%q err=%v", name, b, err)
		}
	}
}

func TestLiveKeepsReadingUntilEveryMessageIsAnswered(t *testing.T) {
	l := NewLive(20 * time.Second)
	got := record(l)
	l.OnText = func(string) { l.Push("7", "間際"); l.Close() }
	res, _, err := runLive(t, `text 完了 null; read -r second; result 完了; taken "$second"; result 次の答え; cat >/dev/null`, l)
	if err != nil || res.Text != "次の答え" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if want := []string{"result 完了 <nil> true", "taken 7", "result 次の答え <nil> false"}; !slices.Equal(*got, want) {
		t.Errorf("got %q", *got)
	}
}

func TestLiveKeepsTheLastResultOfBackgroundWork(t *testing.T) {
	res, _, err := runLive(t, `result 始めた; cat >/dev/null; result 終わった`, NewLive(20*time.Second))
	if err != nil || res.Text != "終わった" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestLiveFailures(t *testing.T) {
	push := func(l *Live) { l.OnText = func(string) { l.Push("7", "x") } }
	cases := []struct {
		name, script, want string
		prepare            func(*Live)
	}{
		{"crash before a result", `echo broken >&2; exit 3`, "exit status 3: broken", nil},
		{"crash while answering a later message", `text a null; read -r b; result 完了; taken "$b"; echo broken >&2; exit 3`, "exit status 3: broken", push},
		{"reported error", `echo '{"type":"result","is_error":true,"subtype":"limit","result":"wait"}'; cat >/dev/null; exit 1`, "claude: limit: wait", nil},
		{"no result", `:`, "parse output", nil},
	}
	for _, c := range cases {
		l := NewLive(20 * time.Second)
		if c.prepare != nil {
			c.prepare(l)
		}
		if _, _, err := runLive(t, c.script, l); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v", c.name, err)
		}
		if l.Push("9", "x") {
			t.Errorf("%s: must refuse messages after the run", c.name)
		}
	}
}

func TestLiveTimesOut(t *testing.T) {
	cases := []struct {
		name, script string
		least        time.Duration
	}{
		{"before a result", `exec sleep 30`, 2 * time.Second},
		{"after a result", `text a null; read -r b; sleep 1; result 完了; taken "$b"; exec sleep 30`, 3 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := NewLive(2 * time.Second)
			l.OnText = func(string) { l.Push("7", "x") }
			start := time.Now()
			if _, _, err := runLive(t, c.script, l); err == nil {
				t.Error("want error")
			}
			if d := time.Since(start); d < c.least || d > 9*time.Second {
				t.Errorf("took %s", d)
			}
		})
	}
}

func TestLiveReportsWorkCutAfterAResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	l := NewLive(20 * time.Second)
	got := record(l)
	res, err := stub(t, scriptHead+`result 始めた; exec sleep 30`).Run(ctx, Request{Prompt: "x", Dir: t.TempDir(), Live: l})
	if err == nil || res.Text != "" || !slices.Equal(*got, []string{"result 始めた <nil> false"}) {
		t.Errorf("res=%+v err=%v got=%q", res, err, *got)
	}
}

func TestLiveReadsOnWhileACallbackIsSlow(t *testing.T) {
	l := NewLive(20 * time.Second)
	got := record(l)
	release := make(chan struct{})
	l.OnText = func(string) { <-release }
	l.Push("7", "x")
	read := make(chan struct{})
	go func() {
		defer close(read)
		for deadline := time.Now().Add(5 * time.Second); !l.isClosed(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("stopped reading during a slow callback")
				return
			}
		}
	}()
	go func() { <-read; close(release) }()
	res, _, err := runLive(t, `read -r b; text 返事 null; taken "$b"; result 完了; cat >/dev/null`, l)
	if err != nil || res.Text != "完了" || !slices.Equal(*got, []string{"taken 7", "result 完了 <nil> false"}) {
		t.Errorf("res=%+v err=%v got=%q", res, err, *got)
	}
}

func (l *Live) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}
