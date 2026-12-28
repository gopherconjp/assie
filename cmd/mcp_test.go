package cmd

//go:generate go tool mimic gen -o asker_mock_test.go -pkg cmd github.com/gopherconjp/assie/internal/app/assistant/approval Asker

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
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
)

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
	t.Setenv("ASSIE_TURN", "k1")
	path := filepath.Join(shortDir(t), "p.sock")
	ln := listen(t, path)
	asker := &AskerMock{AskPermissionFunc: func(context.Context, approval.Request) (approval.Decision, error) {
		return approval.Decision{Allow: true}, nil
	}}
	go func() { _ = permission.Serve(t.Context(), ln, asker, slog.New(slog.DiscardHandler)) }()
	talkMCP(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{},"turn":"偽の鍵"}}}`, approval.MCPCommand, "--socket", path)
	if got := asker.AskPermissionCalls(); len(got) != 1 || got[0].Req.Turn != "k1" {
		t.Errorf("asked=%+v", got)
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
