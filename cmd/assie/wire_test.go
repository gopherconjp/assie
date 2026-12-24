package main

import (
	"bytes"
	"context"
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
	"github.com/gopherconjp/assie/internal/store"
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
	root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"arguments":{"tool_name":"Bash","input":{},"from":"偽の出どころ"}}}`))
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

func query(name string, args any) agent.Query {
	q, err := agent.NewQuery(name, args)
	if err != nil {
		panic(err)
	}
	return q
}

func TestQueriesReachTheDaemonAsWritten(t *testing.T) {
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
		{[]string{"notes", "--version", "v", "--old", "- a", "--new", ""}, query(agent.QueryEditNotes, agent.EditNotesArgs{Version: "v", Old: "- a"})},
		{[]string{"routines", "--file"}, agent.Query{Name: agent.QueryRoutineItems}},
		{
			[]string{"routines", "--version", "v", "--add", "--name", "朝", "--at", "09:00", "--days", "0,5", "--prompt", "- p\n- q"},
			query(agent.QueryAddRoutine, agent.AddRoutineArgs{Version: "v", Routine: config.Routine{Name: "朝", At: "09:00", Days: []int{0, 5}, Prompt: "- p\n- q"}}),
		},
		{
			[]string{"routines", "--version", "v", "--change", "2", "--current", "朝", "--every", "90m"},
			query(agent.QueryChangeRoutine, agent.ChangeRoutineArgs{Version: "v", Number: 2, Current: "朝", Routine: config.Routine{Every: 90 * time.Minute}}),
		},
		{
			[]string{"routines", "--version", "v", "--change", "2", "--current", "朝", "--after-gap", "30m"},
			query(agent.QueryChangeRoutine, agent.ChangeRoutineArgs{Version: "v", Number: 2, Current: "朝", Routine: config.Routine{AfterGap: 30 * time.Minute}}),
		},
		{[]string{"routines", "--version", "v", "--remove", "#3", "--current", "朝"}, query(agent.QueryRemoveRoutine, agent.RemoveRoutineArgs{Version: "v", Number: 3, Current: "朝"})},
		{[]string{"routines"}, agent.Query{Name: agent.QueryRoutines}},
		{[]string{"status"}, agent.Query{Name: agent.QueryStatus}},
		{[]string{"board"}, agent.Query{Name: agent.QueryBoard}},
		{[]string{"deploy"}, agent.Query{Name: agent.QueryDeploy}},
		{[]string{"resend", "3", "#1"}, query(agent.QueryResend, agent.ResendArgs{ItemIDs: []int{3, 1}})},
		{[]string{"resend", "--all"}, query(agent.QueryResend, agent.ResendArgs{All: true})},
		{[]string{"close", "#2", "送った"}, query(agent.QueryClose, agent.CloseArgs{ItemID: 2, Reason: "送った"})},
		{[]string{"ask", "--list"}, agent.Query{Name: agent.QueryQuestions}},
		{[]string{"ask", "--withdraw", "7", "8"}, query(agent.QueryWithdraw, agent.WithdrawArgs{QuestionIDs: []int{7, 8}})},
		{
			[]string{"ask", "--recommend", "2", "--then", "直す", "--replace", "7,8", "どれ", "A=a=b", "B="},
			query(agent.QueryAsk, agent.AskArgs{Text: "どれ", Recommend: 2, Then: "直す", Replace: []int{7, 8}, Options: []store.Option{{Label: "A", Description: "a=b"}, {Label: "B"}}}),
		},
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
