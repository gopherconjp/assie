package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant"
)

type fromAsker chan string

func (f fromAsker) AskPermission(_ context.Context, req permission.Request) (permission.Decision, error) {
	f <- req.From
	return permission.Decision{Allow: true}, nil
}

func Test_permissionMCPCommand(t *testing.T) {
	t.Parallel()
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

func Test_turnMCPCommand(t *testing.T) {
	t.Setenv("ASSIE_TURN", "k1")
	for _, c := range []struct {
		command string
		want    []string
	}{
		{assistant.GuestMCPCommand, []string{assistant.ToolFetch, assistant.ToolAsk, assistant.ToolQuestions, assistant.ToolWithdraw}},
		{assistant.DMMCPCommand, []string{assistant.ToolReply}},
	} {
		root := newRoot()
		var out bytes.Buffer
		root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		root.SetOut(&out)
		root.SetArgs([]string{c.command})
		if err := root.Execute(); err != nil {
			t.Fatalf("%s: %v", c.command, err)
		}
		var reply struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %v: %s", c.command, err, out.String())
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
