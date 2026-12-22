package permission

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain は、環境変数で頼まれたときだけ、このテストのバイナリを MCP サーバーとして動かす（E2E で claude から起動する）。
func TestMain(m *testing.M) {
	if socket := os.Getenv("PERMISSION_TEST_MCP_SOCKET"); socket != "" {
		if err := ServeMCP(context.Background(), os.Stdin, os.Stdout, socket); err != nil {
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
	// unix socket のパスは短くないと作れないので、TempDir ではなく /tmp 直下に作る。
	dir, err := os.MkdirTemp("/tmp", "perm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Listen(ctx, socket, asker, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for range 100 {
		if _, err := os.Stat(socket); err == nil {
			return socket
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("socket not ready")
	return ""
}

func TestServeMCPAsksOwner(t *testing.T) {
	asker := &fakeAsker{d: Decision{Message: "だめ"}}
	socket := listen(t, asker)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{"command":"rm -rf x"}}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := ServeMCP(context.Background(), strings.NewReader(in), &out, socket); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 responses (no reply to notifications): %q", lines)
	}
	if !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], `"approve"`) {
		t.Errorf("init/list: %q", lines[:2])
	}
	var call struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &call); err != nil || len(call.Result.Content) != 1 {
		t.Fatalf("call: %q %v", lines[2], err)
	}
	if got := call.Result.Content[0].Text; got != `{"behavior":"deny","message":"だめ"}` {
		t.Errorf("text=%s", got)
	}
	if len(asker.reqs) != 1 || asker.reqs[0].ToolName != "Bash" || !strings.Contains(string(asker.reqs[0].Input), "rm -rf x") {
		t.Errorf("reqs=%+v", asker.reqs)
	}
}

func TestAllowKeepsInput(t *testing.T) {
	req := Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
	b, err := json.Marshal(responseFor(req, Decision{Allow: true}))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"behavior":"allow","updatedInput":{"command":"ls"}}` {
		t.Errorf("got %s", b)
	}
}

// TestE2EClaudeAsksThroughTool は本物の claude が、許可されていない道具を使う前にこの MCP の道具を呼ぶことを確かめる。
// DISCORD_AGENT_E2E=1 のときだけ動く。
func TestE2EClaudeAsksThroughTool(t *testing.T) {
	if os.Getenv("DISCORD_AGENT_E2E") == "" {
		t.Skip("DISCORD_AGENT_E2E=1 で動く")
	}
	asker := &fakeAsker{d: Decision{Allow: true}}
	socket := listen(t, asker)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		ServerName: map[string]any{"command": bin, "args": []string{}, "env": map[string]string{"PERMISSION_TEST_MCP_SOCKET": socket}},
	}})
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
