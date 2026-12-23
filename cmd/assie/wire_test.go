package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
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
