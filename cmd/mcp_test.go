package cmd

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/pkg/mcp/mcptest"
)

type fromAsker chan string

func (f fromAsker) AskPermission(_ context.Context, req permission.Request) (permission.Decision, error) {
	f <- req.From
	return permission.Decision{Allow: true}, nil
}

func runCommand(args ...string) func(context.Context, io.Reader, io.Writer) error {
	return func(ctx context.Context, in io.Reader, out io.Writer) error {
		root := newRoot()
		root.SetIn(in)
		root.SetOut(out)
		root.SetArgs(args)
		return root.ExecuteContext(ctx)
	}
}

func Test_permissionMCPCommand(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortDir(t), "p.sock")
	ln := listen(t, path)
	asked := make(fromAsker, 1)
	go func() { _ = permission.Serve(t.Context(), ln, asked, slog.New(slog.DiscardHandler)) }()
	client := mcptest.Connect(t, runCommand(permission.MCPCommand, "--socket", path, "--from", "DM の会話"))
	client.Call(t, permission.ToolName, `{"tool_name":"Bash","input":{},"from":"偽の出どころ"}`)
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
		{assistant.GuestMCPCommand, []string{assistant.ToolAsk, assistant.ToolFetch, assistant.ToolQuestions, assistant.ToolWithdraw}},
		{assistant.DMMCPCommand, []string{assistant.ToolReply}},
	} {
		var got []string
		for tool, err := range mcptest.Connect(t, runCommand(c.command)).Tools(t.Context(), nil) {
			if err != nil {
				t.Fatalf("%s: %v", c.command, err)
			}
			got = append(got, tool.Name)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.command, got, c.want)
		}
	}
}
