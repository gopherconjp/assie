package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
)

const fakeClaude = `echo "$@" > "$(dirname "$0")/args"
uuid() { printf %s "$1" | sed 's/.*"uuid":"\([^"]*\)".*/\1/'; }
taken() { echo "{\"type\":\"user\",\"isReplay\":true,\"uuid\":\"$(uuid "$1")\"}"; }
result() { echo "{\"type\":\"result\",\"result\":\"$1\",\"session_id\":\"s\"}"; }
echo noise
read -r first; taken "$first"
`

func record(l *ai.Live) *[]string {
	var got []string
	l.OnTaken = func(id string) { got = append(got, "taken "+id) }
	l.OnResult = func(res ai.Result, err error, more bool) {
		got = append(got, fmt.Sprintf("result %s %v %t", res.Text, err, more))
	}
	return &got
}

func runLive(t *testing.T, script string, l *ai.Live) (ai.Result, CLI, error) {
	t.Helper()
	cli := stub(t, fakeClaude+script)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res, err := cli.Run(ctx, ai.Request{Prompt: "お願い", Dir: t.TempDir(), Live: l})
	return res, cli, err
}

func TestCLI_execLive(t *testing.T) {
	t.Parallel()
	t.Run("hands over messages during the run", func(t *testing.T) {
		t.Parallel()
		l := ai.NewLive(20 * time.Second)
		got := record(l)
		l.OnTaken = func(id string) {
			*got = append(*got, "taken "+id)
			if id == "6" && !l.Push("7", "質問\n二行目") {
				t.Error("must accept a message during the run")
			}
		}
		l.Push("6", "先の質問")
		res, cli, err := runLive(t, `read -r before; taken "$before"
read -r second; printf %s "$second" > "$(dirname "$0")/second"; taken "$second"; result 完了; cat >/dev/null`, l)
		if err != nil || res.Text != "完了" || res.SessionID != "s" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if want := []string{"taken 6", "taken 7", "result 完了 <nil> false"}; !slices.Equal(*got, want) {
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
	})

	t.Run("keeps reading until every message is answered", func(t *testing.T) {
		t.Parallel()
		l := ai.NewLive(20 * time.Second)
		got := record(l)
		l.Push("7", "間際")
		l.Close()
		res, _, err := runLive(t, `read -r second; result 完了; taken "$second"; result 次の答え; cat >/dev/null`, l)
		if err != nil || res.Text != "次の答え" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if want := []string{"result 完了 <nil> true", "taken 7", "result 次の答え <nil> false"}; !slices.Equal(*got, want) {
			t.Errorf("got %q", *got)
		}
	})

	t.Run("keeps the last result of background work", func(t *testing.T) {
		t.Parallel()
		res, _, err := runLive(t, `result 始めた; cat >/dev/null; result 終わった`, ai.NewLive(20*time.Second))
		if err != nil || res.Text != "終わった" {
			t.Errorf("res=%+v err=%v", res, err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()
		push := func(l *ai.Live) { l.Push("7", "x") }
		cases := []struct {
			name, script, want string
			prepare            func(*ai.Live)
		}{
			{"crash before a result", `echo broken >&2; exit 3`, "exit status 3: broken", nil},
			{"crash while answering a later message", `read -r b; result 完了; taken "$b"; echo broken >&2; exit 3`, "exit status 3: broken", push},
			{"reported error", `echo '{"type":"result","is_error":true,"subtype":"limit","result":"wait"}'; cat >/dev/null; exit 1`, "claude: limit: wait", nil},
			{"no result", `:`, "parse output", nil},
		}
		for _, c := range cases {
			l := ai.NewLive(20 * time.Second)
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
	})

	t.Run("times out", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, script string
			least        time.Duration
		}{
			{"before a result", `exec sleep 30`, 2 * time.Second},
			{"after a result", `read -r b; sleep 1; result 完了; taken "$b"; exec sleep 30`, 3 * time.Second},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				l := ai.NewLive(2 * time.Second)
				l.Push("7", "x")
				start := time.Now()
				if _, _, err := runLive(t, c.script, l); err == nil {
					t.Error("want error")
				}
				if d := time.Since(start); d < c.least || d > 9*time.Second {
					t.Errorf("took %s", d)
				}
			})
		}
	})

	t.Run("reports work cut after a result", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		l := ai.NewLive(20 * time.Second)
		got := record(l)
		res, err := stub(t, fakeClaude+`result 始めた; exec sleep 30`).Run(ctx, ai.Request{Prompt: "x", Dir: t.TempDir(), Live: l})
		if err == nil || res.Text != "" || !slices.Equal(*got, []string{"result 始めた <nil> false"}) {
			t.Errorf("res=%+v err=%v got=%q", res, err, *got)
		}
	})

	t.Run("reads on while a callback is slow", func(t *testing.T) {
		t.Parallel()
		l := ai.NewLive(20 * time.Second)
		got := record(l)
		release := make(chan struct{})
		l.OnTaken = func(id string) {
			<-release
			*got = append(*got, "taken "+id)
		}
		l.Push("7", "x")
		finished := filepath.Join(t.TempDir(), "finished")
		read := make(chan struct{})
		go func() {
			defer close(read)
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(finished); err == nil {
					return
				}
				if time.Now().After(deadline) {
					t.Error("stopped reading during a slow callback")
					return
				}
			}
		}()
		go func() { <-read; close(release) }()
		res, _, err := runLive(t, `read -r b; taken "$b"; result 完了; cat >/dev/null; echo > "`+finished+`"`, l)
		if err != nil || res.Text != "完了" || !slices.Equal(*got, []string{"taken 7", "result 完了 <nil> false"}) {
			t.Errorf("res=%+v err=%v got=%q", res, err, *got)
		}
	})

	t.Run("keeps the answer when stopped during the last callback", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		l := ai.NewLive(20 * time.Second)
		var done atomic.Bool
		l.OnResult = func(ai.Result, error, bool) {
			time.Sleep(time.Second)
			cancel()
			done.Store(true)
		}
		res, err := stub(t, fakeClaude+`result 完了; cat >/dev/null`).Run(ctx, ai.Request{Prompt: "x", Dir: t.TempDir(), Live: l})
		if err != nil || res.Text != "完了" || !done.Load() {
			t.Errorf("res=%+v done=%v err=%v", res, done.Load(), err)
		}
	})

	t.Run("stops at a broken conversation", func(t *testing.T) {
		t.Parallel()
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
				l := ai.NewLive(20 * time.Second)
				got := record(l)
				l.Push("7", "まだ渡っていない")
				start := time.Now()
				_, _, err := runLive(t, c.script, l)
				if f, ok := errors.AsType[ai.RunError](err); !ok || f.Cause != ai.CauseConversation || f.Acted != c.acted {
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
	})

	t.Run("lets claude clean up after a broken conversation", func(t *testing.T) {
		t.Parallel()
		l := ai.NewLive(20 * time.Second)
		_, cli, err := runLive(t, `trap 'echo done > "$(dirname "$0")/cleaned"; exit 143' TERM; echo '`+tooLong+`'; while :; do sleep 0.1; done`, l)
		if err == nil {
			t.Error("want error")
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(cli.Bin), "cleaned")); err != nil {
			t.Error(err)
		}
	})
}

func Test_userMessage(t *testing.T) {
	t.Parallel()
	got, err := json.Marshal(userMessage(ai.Handover{Key: "k", Text: "一行目\n二行目"}))
	if want := `{"message":{"content":"一行目\n二行目","role":"user"},"parent_tool_use_id":null,"type":"user","uuid":"k"}`; err != nil || string(got) != want {
		t.Errorf("got %s err=%v", got, err)
	}
}

type brokenPipe struct{ writes int }

func (p *brokenPipe) Write([]byte) (int, error) {
	p.writes++
	return 0, errors.New("broken pipe")
}

func Test_sendMessages(t *testing.T) {
	t.Parallel()
	l := ai.NewLive(time.Minute)
	l.Push("7", "x")
	l.Close()
	var p brokenPipe
	sendMessages(&p, "お願い", l)
	if h, ok := l.Next(); p.writes != 1 || !ok || h.Text != "x" {
		t.Errorf("writes=%d h=%+v ok=%v", p.writes, h, ok)
	}
}

func Test_liveOutput_handle(t *testing.T) {
	t.Parallel()
	const (
		assistant = `{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`
		result    = `{"type":"result","result":"完了"}`
		odd       = `{"type":"result","result":"完了","uuid":5}`
	)
	cases := []struct {
		name, line string
		broken     bool
		acted      bool
		told       []string
	}{
		{"taken message", `{"type":"user","isReplay":true,"uuid":"KEY"}`, false, true, []string{"taken 7"}},
		{"someone else's message", `{"type":"user","isReplay":true,"uuid":"other"}`, false, false, nil},
		{"tool result", `{"type":"user","uuid":"KEY"}`, false, false, nil},
		{"replay of another type", `{"type":"system","isReplay":true,"uuid":"KEY"}`, false, false, nil},
		{"replay of a later type", `{"type":"zzz","isReplay":true,"uuid":"KEY"}`, false, false, nil},
		{"tool use", assistant, false, true, nil},
		{"tool use of a subagent", `{"type":"assistant","parent_tool_use_id":"p","message":{"content":[{"type":"tool_use"}]}}`, false, false, nil},
		{"tool use of another type", `{"type":"aaa","message":{"content":[{"type":"tool_use"}]}}`, false, false, nil},
		{"another type of a subagent", `{"type":"aaa","parent_tool_use_id":"p","message":{"content":[{"type":"tool_use"}]}}`, false, false, nil},
		{"text", `{"type":"assistant","message":{"content":[{"type":"text"},{"type":"zzz"}]}}`, false, false, nil},
		{"content that is not a list", `{"type":"assistant","message":{"content":"x"}}`, false, false, nil},
		{"result", result, false, true, []string{"result 完了 <nil> true"}},
		{"failed result", `{"type":"result","is_error":true,"subtype":"limit","result":"wait"}`, false, true, []string{"result wait claude: limit: wait true"}},
		{"tool use after breaking", assistant, true, false, nil},
		{"result after breaking", result, true, false, nil},
		{"noise", `noise`, false, false, nil},
		{"result of another shape", odd, false, false, nil},
		{"result of another shape after breaking", odd, true, false, nil},
		{"tool use in a list of another shape", `{"type":"assistant","message":{"content":[{"type":"tool_use"},5]}}`, false, false, nil},
	}
	t.Run("gives the next answer its own time", func(t *testing.T) {
		t.Parallel()
		l := ai.NewLive(time.Minute)
		l.Push("7", "x")
		h, _ := l.Next()
		renewed := 0
		o := &liveOutput{live: l, tell: make(chan func(), 2), next: func() { renewed++ }}
		o.handle([]byte(result))
		if renewed != 1 {
			t.Errorf("a message is left: renewed=%d", renewed)
		}
		l.Take(h.Key)
		o.handle([]byte(result))
		if renewed != 1 {
			t.Errorf("nothing is left: renewed=%d", renewed)
		}
	})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := ai.NewLive(time.Minute)
			told := record(l)
			l.Push("7", "x")
			h, _ := l.Next()
			o := &liveOutput{live: l, tell: make(chan func(), 1), next: func() {}, stop: func() { t.Error("must go on") }, broken: c.broken}
			o.handle([]byte(strings.ReplaceAll(c.line, "KEY", h.Key)))
			close(o.tell)
			for tell := range o.tell {
				tell()
			}
			if o.acted != c.acted || !slices.Equal(*told, c.told) {
				t.Errorf("acted=%v told=%q", o.acted, *told)
			}
		})
	}
}
