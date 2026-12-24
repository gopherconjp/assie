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

func TestQueriesReachTheDaemonAsWritten(t *testing.T) {
	t.Setenv(config.StateDirEnv, shortDir(t))
	t.Setenv("ASSIE_TURN", "k1")
	ln := listen(t, config.ForClient().QuerySocket())
	got := make(chan any, 1)
	go func() {
		_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q any) (string, error) {
			got <- q
			return "", nil
		}, slog.New(slog.DiscardHandler))
	}()
	for _, c := range []struct {
		args []string
		want string
	}{
		{
			[]string{"notes"},
			`{"turn":"k1","name":"notes"}`,
		},
		{
			[]string{"notes", "edit", "--version", "v", "--old", "- a", "--new", ""},
			`{"turn":"k1","name":"edit-notes","version":"v","old":"- a"}`,
		},
		{
			[]string{"notes", "edit", "--version", "v", "--old", "", "--new", "<b>"},
			`{"turn":"k1","name":"edit-notes","version":"v","new":"<b>"}`,
		},
		{
			[]string{"routines"},
			`{"turn":"k1","name":"routines"}`,
		},
		{
			[]string{"routines", "file"},
			`{"turn":"k1","name":"routine-items"}`,
		},
		{
			[]string{"routines", "add", "--version", "v", "--name", "朝", "--at", "09:00", "--days", "0,5", "--prompt", "- p\n- q"},
			`{"turn":"k1","name":"add-routine","version":"v","routine":{"Name":"朝","Every":0,"AfterGap":0,"At":"09:00","Days":[0,5],"Prompt":"- p\n- q"}}`,
		},
		{
			[]string{"routines", "change", "2", "--version", "v", "--current", "朝", "--every", "90m"},
			`{"turn":"k1","name":"change-routine","version":"v","number":2,"current":"朝","routine":{"Name":"","Every":5400000000000,"AfterGap":0,"At":"","Days":null,"Prompt":""}}`,
		},
		{
			[]string{"routines", "change", "2", "--version", "v", "--current", "朝", "--after-gap", "30m"},
			`{"turn":"k1","name":"change-routine","version":"v","number":2,"current":"朝","routine":{"Name":"","Every":0,"AfterGap":1800000000000,"At":"","Days":null,"Prompt":""}}`,
		},
		{
			[]string{"routines", "remove", "#3", "--version", "v", "--current", "朝"},
			`{"turn":"k1","name":"remove-routine","version":"v","number":3,"current":"朝"}`,
		},
		{
			[]string{"status"},
			`{"turn":"k1","name":"status"}`,
		},
		{
			[]string{"board"},
			`{"turn":"k1","name":"board"}`,
		},
		{
			[]string{"deploy"},
			`{"turn":"k1","name":"deploy"}`,
		},
		{
			[]string{"board", "resend", "3", "#1"},
			`{"turn":"k1","name":"resend","item_ids":[3,1]}`,
		},
		{
			[]string{"board", "resend", "--all"},
			`{"turn":"k1","name":"resend","all":true}`,
		},
		{
			[]string{"board", "close", "#2", "送った"},
			`{"turn":"k1","name":"close","item_id":2,"reason":"送った"}`,
		},
		{
			[]string{"ask", "list"},
			`{"turn":"k1","name":"questions"}`,
		},
		{
			[]string{"ask", "withdraw", "7", "8"},
			`{"turn":"k1","name":"withdraw","question_ids":[7,8]}`,
		},
		{
			[]string{"ask", "--recommend", "2", "--then", "直す", "--replace", "7,8", "どれ", "A=a=b", "B="},
			`{"turn":"k1","name":"ask","text":"どれ","recommend":2,"then":"直す","question_ids":[7,8],"options":[{"label":"A","description":"a=b"},{"label":"B","description":""}]}`,
		},
		{
			[]string{"ask", "--recommend", "1", "--", "list", "A=a", "B=b"},
			`{"turn":"k1","name":"ask","text":"list","recommend":1,"options":[{"label":"A","description":"a"},{"label":"B","description":"b"}]}`,
		},
		{
			[]string{"ask", "--", "withdraw", "1=a", "2=b"},
			`{"turn":"k1","name":"ask","text":"withdraw","options":[{"label":"1","description":"a"},{"label":"2","description":"b"}]}`,
		},
	} {
		root := newRoot()
		root.SetOut(io.Discard)
		root.SetArgs(c.args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%q: %v", c.args, err)
		}
		var want any
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if q := <-got; !reflect.DeepEqual(q, want) {
			t.Errorf("%q: got %+v, want %+v", c.args, q, want)
		}
	}
}

func TestMCPToolsReachTheDaemonWithTheirTurn(t *testing.T) {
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
	for _, c := range []struct{ command, call, want string }{
		{agent.DMMCPCommand, `{"name":"reply","arguments":{"dm":"102","text":"#118 は済み\n東京　です"}}`, `{"name":"reply","turn":"k1","message_id":"102","text":"#118 は済み\n東京　です"}`},
		{agent.GuestMCPCommand, `{"name":"fetch","arguments":{"target":"500"}}`, `{"target":"500","limit":30,"turn":"k1"}`},
		{agent.GuestMCPCommand, `{"name":"ask","arguments":{"question":"どれ？","options":[{"label":"a","description":"b"}],"replace":[3]}}`, `{"name":"ask","turn":"k1","text":"どれ？","options":[{"label":"a","description":"b"}],"question_ids":[3]}`},
		{agent.GuestMCPCommand, `{"name":"questions","arguments":{}}`, `{"name":"questions","turn":"k1"}`},
		{agent.GuestMCPCommand, `{"name":"withdraw","arguments":{"ids":[3]}}`, `{"name":"withdraw","turn":"k1","question_ids":[3]}`},
	} {
		root := newRoot()
		var out bytes.Buffer
		root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + c.call + `}`))
		root.SetOut(&out)
		root.SetArgs([]string{c.command})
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
