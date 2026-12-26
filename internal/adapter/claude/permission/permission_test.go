package permission

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gopherconjp/assie/internal/pkg/mcp"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestMain(m *testing.M) {
	if socket := os.Getenv("PERMISSION_TEST_MCP_SOCKET"); socket != "" {
		if err := ServeMCP(context.Background(), os.Stdin, os.Stdout, socket, ""); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeAsker struct {
	mu   sync.Mutex
	reqs []Request
	d    Decision
}

func (f *fakeAsker) AskPermission(_ context.Context, req Request) (Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	return f.d, nil
}

func listen(t *testing.T, asker Asker) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "perm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := socket.Listen(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, asker, slog.New(slog.DiscardHandler)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return path
}

type askFunc func(context.Context, Request) (Decision, error)

func (f askFunc) AskPermission(ctx context.Context, req Request) (Decision, error) {
	return f(ctx, req)
}

func connect(t *testing.T, server *sdk.Server) *sdk.ClientSession {
	t.Helper()
	ours, theirs := sdk.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), theirs, nil); err != nil {
		t.Fatal(err)
	}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ours, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, server *sdk.Server, arguments string) (text string, isError bool) {
	t.Helper()
	res, err := connect(t, server).CallTool(t.Context(), &sdk.CallToolParams{Name: ToolName, Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("%s: %v", arguments, err)
	}
	content, ok := res.Content[0].(*sdk.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("%s: content=%+v", arguments, res.Content)
	}
	return content.Text, res.IsError
}

func answer(t *testing.T, socket, arguments string) response {
	t.Helper()
	text, _ := call(t, newServer(socket, "DM の会話"), arguments)
	var res response
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func Test_newServer(t *testing.T) {
	t.Parallel()
	t.Run("asks the owner", func(t *testing.T) {
		t.Parallel()
		asker := &fakeAsker{d: Decision{Message: "だめ"}}
		got, _ := call(t, newServer(listen(t, asker), "DM の会話"), `{"tool_name":"Bash","input":{"command":"rm -rf x"}}`)
		if got != `{"behavior":"deny","message":"だめ"}` {
			t.Errorf("text=%s", got)
		}
		if len(asker.reqs) != 1 || asker.reqs[0].ToolName != "Bash" || asker.reqs[0].From != "DM の会話" || !strings.Contains(string(asker.reqs[0].Input), "rm -rf x") {
			t.Errorf("reqs=%+v", asker.reqs)
		}
	})

	t.Run("tool schema matches request", func(t *testing.T) {
		t.Parallel()
		list, err := connect(t, newServer("", "")).ListTools(t.Context(), nil)
		if err != nil || len(list.Tools) != 1 || mcp.ToolName(ServerName, list.Tools[0].Name) != PromptTool {
			t.Fatalf("list=%+v err=%v", list, err)
		}
		schema, err := json.Marshal(list.Tools[0].InputSchema)
		if want := `{"properties":{"input":{"type":"object"},"tool_name":{"type":"string"}},"required":["tool_name","input"],"type":"object"}`; err != nil || string(schema) != want {
			t.Errorf("schema=%s err=%v", schema, err)
		}
	})

	t.Run("allows with the same input", func(t *testing.T) {
		t.Parallel()
		got, _ := call(t, newServer(listen(t, &fakeAsker{d: Decision{Allow: true}}), ""), `{"tool_name":"x","input":{"n":12345678901234567890},"tool_use_id":"t"}`)
		if want := `{"behavior":"allow","updatedInput":{"n":12345678901234567890}}`; got != want {
			t.Errorf("got %s", got)
		}
	})

	t.Run("stops asking when the call is canceled", func(t *testing.T) {
		t.Parallel()
		asked, ended := make(chan struct{}), make(chan struct{})
		client := connect(t, newServer(listen(t, askFunc(func(ctx context.Context, _ Request) (Decision, error) {
			close(asked)
			<-ctx.Done()
			close(ended)
			return Decision{}, ctx.Err()
		})), ""))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			<-asked
			cancel()
		}()
		if _, err := client.CallTool(ctx, &sdk.CallToolParams{Name: ToolName, Arguments: json.RawMessage(`{"tool_name":"Bash","input":{}}`)}); err == nil {
			t.Error("the canceled call was answered")
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the question outlived the call")
		}
	})

	t.Run("call denies when owner cannot be asked", func(t *testing.T) {
		t.Parallel()
		const bash = `{"tool_name":"Bash","input":{}}`
		down := answer(t, filepath.Join(t.TempDir(), "none"), bash)
		if down.Behavior != "deny" || !strings.Contains(down.Message, "オーナーに確認できませんでした") {
			t.Errorf("socket down: %+v", down)
		}
		if text, isError := call(t, newServer("", ""), `{"tool_name":"Bash","input":"ls"}`); !isError {
			t.Errorf("bad params: %s", text)
		}
		socket := listen(t, askFunc(func(context.Context, Request) (Decision, error) {
			return Decision{Allow: true}, errors.New("discord is down")
		}))
		failed := answer(t, socket, bash)
		if failed.Behavior != "deny" || failed.Message != "確認できませんでした: discord is down" {
			t.Errorf("asker failed: %+v", failed)
		}
	})
}

func Test_responseFor(t *testing.T) {
	t.Parallel()
	t.Run("allow keeps input", func(t *testing.T) {
		t.Parallel()
		req := Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
		b, err := json.Marshal(responseFor(req, Decision{Allow: true}))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != `{"behavior":"allow","updatedInput":{"command":"ls"}}` {
			t.Errorf("got %s", b)
		}
	})

	t.Run("deny always has reason", func(t *testing.T) {
		t.Parallel()
		if got := responseFor(Request{}, Decision{}); got.Behavior != "deny" || got.Message != "オーナーが許可しませんでした" {
			t.Errorf("got %+v", got)
		}
	})
}

//nolint:paralleltest
func TestE2EClaudeAsksThroughTool(t *testing.T) {
	if os.Getenv("ASSIE_E2E") == "" {
		t.Skip("ASSIE_E2E=1 で動く")
	}
	asker := &fakeAsker{d: Decision{Allow: true}}
	path := listen(t, asker)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{ServerName: map[string]any{"command": bin, "args": []string{}, "env": map[string]string{"PERMISSION_TEST_MCP_SOCKET": path}}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--output-format", "json", "--model", "haiku",
		"--no-session-persistence", "--setting-sources", "", "--strict-mcp-config",
		"--mcp-config", string(cfg), "--permission-prompt-tool", PromptTool,
		"--tools", "Bash")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("Bash で `touch perm-file && echo perm-ok` を実行し、出力だけを返して。")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("claude: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "perm-ok") {
		t.Errorf("output=%s", out)
	}
	if len(asker.reqs) == 0 || asker.reqs[0].ToolName != "Bash" {
		t.Errorf("reqs=%+v", asker.reqs)
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	asked, ended := make(chan struct{}), make(chan struct{})
	socket := listen(t, askFunc(func(ctx context.Context, _ Request) (Decision, error) {
		close(asked)
		<-ctx.Done()
		close(ended)
		return Decision{}, ctx.Err()
	}))
	conn, err := new(net.Dialer).DialContext(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(conn).Encode(Request{ToolName: "Bash"}); err != nil {
		t.Fatal(err)
	}
	<-asked
	select {
	case <-ended:
		t.Error("the question ended while the caller was waiting")
	case <-time.After(20 * time.Millisecond):
	}
	_ = conn.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the question outlived the caller")
	}
}

func Test_handle(t *testing.T) {
	t.Parallel()
	for _, leaves := range []bool{false, true} {
		client, conn := net.Pipe()
		asker := askFunc(func(context.Context, Request) (Decision, error) {
			if leaves {
				_ = client.Close()
			}
			return Decision{Allow: true}, nil
		})
		go func() {
			_, _ = io.WriteString(client, "{}\n")
			_, _ = io.Copy(io.Discard, client)
		}()
		err := handle(t.Context(), conn, asker)
		if !leaves && err != nil || leaves && (err == nil || !strings.HasPrefix(err.Error(), "send the decision: ")) {
			t.Errorf("leaves=%v err=%v", leaves, err)
		}
		_ = client.Close()
	}
}

func TestMCPServer(t *testing.T) {
	t.Parallel()
	want := `{"mcpServers":{"assie":{"args":["permission-mcp","--socket","/s","--from","DM の会話"],"command":"/bin/assie"}}}`
	if got := mcp.Config(map[string]mcp.ServerCommand{ServerName: MCPServer("/bin/assie", "/s", "DM の会話")}); got != want {
		t.Errorf("got %s", got)
	}
}
