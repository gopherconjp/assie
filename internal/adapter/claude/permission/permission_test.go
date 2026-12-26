package permission

import (
	"bytes"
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

func serve(t *testing.T, socket string, in ...string) []string {
	t.Helper()
	var out bytes.Buffer
	if err := ServeMCP(t.Context(), strings.NewReader(strings.Join(in, "\n")), &out, socket, "DM の会話"); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

func answerText(t *testing.T, line string) string {
	t.Helper()
	var call struct {
		Result struct {
			Content []struct{ Type, Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &call); err != nil || len(call.Result.Content) != 1 || call.Result.Content[0].Type != "text" {
		t.Fatalf("call: %q %v", line, err)
	}
	return call.Result.Content[0].Text
}

func answer(t *testing.T, line string) response {
	t.Helper()
	var res response
	if err := json.Unmarshal([]byte(answerText(t, line)), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestServeMCP(t *testing.T) {
	t.Parallel()
	t.Run("asks the owner", func(t *testing.T) {
		t.Parallel()
		asker := &fakeAsker{d: Decision{Message: "だめ"}}
		path := listen(t, asker)
		lines := serve(t, path,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{"command":"rm -rf x"}}}}`,
		)
		if len(lines) != 3 {
			t.Fatalf("want 3 responses (no reply to notifications): %q", lines)
		}
		if !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], `"approve"`) {
			t.Errorf("init/list: %q", lines[:2])
		}
		if got := answerText(t, lines[2]); got != `{"behavior":"deny","message":"だめ"}` {
			t.Errorf("text=%s", got)
		}
		if len(asker.reqs) != 1 || asker.reqs[0].ToolName != "Bash" || asker.reqs[0].From != "DM の会話" || !strings.Contains(string(asker.reqs[0].Input), "rm -rf x") {
			t.Errorf("reqs=%+v", asker.reqs)
		}
	})

	t.Run("protocol", func(t *testing.T) {
		t.Parallel()
		got := serve(t, "", "broken",
			`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		)
		want := []string{`{"jsonrpc":"2.0","id":1,"result":{}}`, `{"jsonrpc":"2.0","id":2,"error":{"code":-32601,"message":"method not found: resources/list"}}`}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("got %q", got)
		}
	})

	t.Run("tool schema matches request", func(t *testing.T) {
		t.Parallel()
		var list struct {
			Result struct {
				Tools []struct {
					Name        string `json:"name"`
					InputSchema struct {
						Type       string                       `json:"type"`
						Properties map[string]map[string]string `json:"properties"`
						Required   []string                     `json:"required"`
					} `json:"inputSchema"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(serve(t, "", `{"id":1,"method":"tools/list"}`)[0]), &list); err != nil || len(list.Result.Tools) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		tool := list.Result.Tools[0]
		s := tool.InputSchema
		if "mcp__"+ServerName+"__"+tool.Name != PromptTool || s.Type != "object" || strings.Join(s.Required, ",") != "tool_name,input" {
			t.Errorf("tool=%+v", tool)
		}
		if s.Properties["tool_name"]["type"] != "string" || s.Properties["input"]["type"] != "object" {
			t.Errorf("properties=%v", s.Properties)
		}
	})

	t.Run("call denies when owner cannot be asked", func(t *testing.T) {
		t.Parallel()
		call := `{"id":1,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{}}}}`
		down := answer(t, serve(t, filepath.Join(t.TempDir(), "none"), call)[0])
		if down.Behavior != "deny" || !strings.Contains(down.Message, "オーナーに確認できませんでした") {
			t.Errorf("socket down: %+v", down)
		}
		unreadable := answer(t, serve(t, "", `{"id":1,"method":"tools/call","params":{"name":"approve","arguments":[]}}`)[0])
		if unreadable.Behavior != "deny" || !strings.Contains(unreadable.Message, "読めませんでした") {
			t.Errorf("bad params: %+v", unreadable)
		}
		socket := listen(t, askFunc(func(context.Context, Request) (Decision, error) {
			return Decision{Allow: true}, errors.New("discord is down")
		}))
		failed := answer(t, serve(t, socket, call)[0])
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
