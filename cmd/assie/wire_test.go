package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/socket"
)

func listen(t *testing.T, path string) *socket.Listener {
	t.Helper()
	ln, err := socket.Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ln.Close)
	return ln
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestQueriesCarryTheTurn(t *testing.T) {
	t.Setenv(config.StateDirEnv, shortDir(t))
	t.Setenv("ASSIE_TURN", "k1")
	ln := listen(t, config.ForClient().QuerySocket())
	go func() {
		_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q agent.Query) (string, error) { return "turn=" + q.Turn, nil }, slog.New(slog.DiscardHandler))
	}()
	root := newRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"board"})
	if err := root.Execute(); err != nil || !strings.Contains(out.String(), "turn=k1") {
		t.Errorf("out=%q err=%v", out.String(), err)
	}
}

type fromAsker chan string

func (f fromAsker) AskPermission(_ context.Context, req permission.Request) (permission.Decision, error) {
	f <- req.From
	return permission.Decision{Allow: true}, nil
}

func TestPermissionMCPTellsWhichWorkAsks(t *testing.T) {
	path := filepath.Join(shortDir(t), "p.sock")
	ln := listen(t, path)
	asked := make(fromAsker, 1)
	go func() { _ = permission.Serve(t.Context(), ln, asked, slog.New(slog.DiscardHandler)) }()
	root := newRoot()
	root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{},"from":"偽の出どころ"}}}`))
	root.SetOut(io.Discard)
	root.SetArgs([]string{permission.MCPCommand, "--socket", path, "--from", "DM の会話"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	select {
	case from := <-asked:
		if from != "DM の会話" {
			t.Errorf("from=%q", from)
		}
	default:
		t.Error("the owner was not asked")
	}
}

func TestEditsReachTheDaemonAsWritten(t *testing.T) {
	t.Setenv(config.StateDirEnv, shortDir(t))
	t.Setenv("ASSIE_TURN", "k1")
	ln := listen(t, config.ForClient().QuerySocket())
	got := make(chan agent.Query, 1)
	go func() {
		_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q agent.Query) (string, error) {
			got <- q
			return "", nil
		}, slog.New(slog.DiscardHandler))
	}()
	for _, c := range []struct {
		args []string
		want agent.Query
	}{
		{[]string{"notes"}, agent.Query{Name: agent.QueryNotes}},
		{[]string{"notes", "--version", "v", "--old", "- a", "--new", ""}, agent.Query{Name: agent.QueryEditNotes, Version: "v", Old: "- a"}},
		{[]string{"routines", "--file"}, agent.Query{Name: agent.QueryRoutineItems}},
		{
			[]string{"routines", "--version", "v", "--add", "--name", "朝", "--at", "09:00", "--days", "0,5", "--prompt", "- p\n- q"},
			agent.Query{Name: agent.QueryAddRoutine, Version: "v", Routine: config.Routine{Name: "朝", At: "09:00", Days: []int{0, 5}, Prompt: "- p\n- q"}},
		},
		{
			[]string{"routines", "--version", "v", "--change", "2", "--current", "朝", "--every", "90m"},
			agent.Query{Name: agent.QueryChangeRoutine, Version: "v", Number: 2, Current: "朝", Routine: config.Routine{Every: 90 * time.Minute}},
		},
		{
			[]string{"routines", "--version", "v", "--change", "2", "--current", "朝", "--after-gap", "30m"},
			agent.Query{Name: agent.QueryChangeRoutine, Version: "v", Number: 2, Current: "朝", Routine: config.Routine{AfterGap: 30 * time.Minute}},
		},
		{[]string{"routines", "--version", "v", "--remove", "#3", "--current", "朝"}, agent.Query{Name: agent.QueryRemoveRoutine, Version: "v", Number: 3, Current: "朝"}},
	} {
		root := newRoot()
		root.SetOut(io.Discard)
		root.SetArgs(c.args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%q: %v", c.args, err)
		}
		c.want.Turn = "k1"
		if q := <-got; !reflect.DeepEqual(q, c.want) {
			t.Errorf("%q: got %+v, want %+v", c.args, q, c.want)
		}
	}
}

func TestGuestToolsReachTheDaemonWithTheirTurn(t *testing.T) {
	t.Setenv(config.StateDirEnv, shortDir(t))
	t.Setenv("ASSIE_TURN", "k1")
	got := make(chan string, 4)
	serve := func(path string) {
		ln := listen(t, path)
		go func() {
			_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q json.RawMessage) (string, error) {
				got <- string(q)
				return "ok", nil
			}, slog.New(slog.DiscardHandler))
		}()
	}
	serve(config.ForClient().QuerySocket())
	serve(config.ForClient().FetchSocket())
	for _, c := range []struct{ call, want string }{
		{`{"name":"fetch","arguments":{"target":"500"}}`, `{"target":"500","limit":30,"turn":"k1"}`},
		{`{"name":"ask","arguments":{"question":"どれ？","options":[{"label":"a","description":"b"}],"replace":[3]}}`, `{"name":"ask","turn":"k1","text":"どれ？","options":[{"label":"a","description":"b"}],"question_ids":[3]}`},
		{`{"name":"questions","arguments":{}}`, `{"name":"questions","turn":"k1"}`},
		{`{"name":"withdraw","arguments":{"ids":[3]}}`, `{"name":"withdraw","turn":"k1","question_ids":[3]}`},
	} {
		root := newRoot()
		var out bytes.Buffer
		root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + c.call + `}`))
		root.SetOut(&out)
		root.SetArgs([]string{agent.GuestMCPCommand})
		if err := root.Execute(); err != nil || strings.Contains(out.String(), "isError") {
			t.Fatalf("%s: out=%s err=%v", c.call, out.String(), err)
		}
		if q := <-got; q != c.want {
			t.Errorf("got %s, want %s", q, c.want)
		}
	}
	t.Setenv("ASSIE_TURN", "")
	root := newRoot()
	root.SetArgs([]string{agent.GuestMCPCommand})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	if err := root.Execute(); err == nil {
		t.Error("without a turn the requester is unknown")
	}
}
