package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant"
)

type fromAsker chan permission.Request

func (f fromAsker) AskPermission(_ context.Context, req permission.Request) (permission.Decision, error) {
	f <- req
	return permission.Decision{Allow: true}, nil
}

func talkMCP(t *testing.T, request string, args ...string) string {
	t.Helper()
	in, toServer := io.Pipe()
	fromServer, out := io.Pipe()
	root := newRoot()
	root.SetIn(in)
	root.SetOut(out)
	root.SetArgs(args)
	done := make(chan error, 1)
	go func() {
		err := root.Execute()
		_ = out.Close()
		done <- err
	}()
	lines := bufio.NewScanner(fromServer)
	for _, line := range []string{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, request} {
		if _, err := io.WriteString(toServer, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if !lines.Scan() {
			t.Fatalf("no reply to %s: %v", line, lines.Err())
		}
		if line != request {
			_, _ = io.WriteString(toServer, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
		}
	}
	_ = toServer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return lines.Text()
}

func Test_permissionMCPCommand(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortDir(t), "p.sock")
	ln := listen(t, path)
	asked := make(fromAsker, 1)
	go func() { _ = permission.Serve(t.Context(), ln, asked, slog.New(slog.DiscardHandler)) }()
	talkMCP(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{},"from":"偽の出どころ","turn":"偽の鍵"}}}`, permission.MCPCommand, "--socket", path, "--from", "DM の会話", "--turn", "k1")
	select {
	case req := <-asked:
		if req.From != "DM の会話" || req.Turn != "k1" {
			t.Errorf("req=%+v", req)
		}
	default:
		t.Error("the owner was not asked")
	}
}

func Test_turnMCPCommand(t *testing.T) {
	t.Setenv("ASSIE_TURN", "k1")
	for _, c := range []struct {
		command string
		want    []string
	}{
		{assistant.GuestMCPCommand, []string{assistant.ToolAsk, assistant.ToolFetch, assistant.ToolQuestions, assistant.ToolWithdraw}},
		{assistant.DMMCPCommand, []string{assistant.ToolReply}},
	} {
		var reply struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(talkMCP(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, c.command)), &reply); err != nil {
			t.Fatalf("%s: %v", c.command, err)
		}
		var got []string
		for _, tool := range reply.Result.Tools {
			got = append(got, tool.Name)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.command, got, c.want)
		}
	}
}
