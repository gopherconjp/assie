package permission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/mcp"
)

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

func answer(t *testing.T, line string) response {
	t.Helper()
	var call struct {
		Result struct {
			Content []struct{ Type, Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &call); err != nil || len(call.Result.Content) != 1 || call.Result.Content[0].Type != "text" {
		t.Fatalf("call: %q %v", line, err)
	}
	var res response
	if err := json.Unmarshal([]byte(call.Result.Content[0].Text), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestServeMCPProtocol(t *testing.T) {
	got := serve(t, "", "broken",
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
	)
	want := []string{
		`{"jsonrpc":"2.0","id":1,"result":{}}`,
		`{"jsonrpc":"2.0","id":2,"error":{"code":-32601,"message":"method not found: resources/list"}}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
}

func TestToolSchemaMatchesRequest(t *testing.T) {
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
}

func TestCallDeniesWhenOwnerCannotBeAsked(t *testing.T) {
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
}

func TestDenyAlwaysHasReason(t *testing.T) {
	if got := responseFor(Request{}, Decision{}); got.Behavior != "deny" || got.Message != "オーナーが許可しませんでした" {
		t.Errorf("got %+v", got)
	}
}

func TestQuestionEndsWhenCallerLeaves(t *testing.T) {
	asked, ended := make(chan struct{}), make(chan struct{})
	socket := listen(t, askFunc(func(ctx context.Context, _ Request) (Decision, error) {
		close(asked)
		<-ctx.Done()
		close(ended)
		return Decision{}, ctx.Err()
	}))
	conn, err := net.Dial("unix", socket)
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

func TestMCPServer(t *testing.T) {
	want := `{"mcpServers":{"assie":{"args":["permission-mcp","--socket","/s","--from","DM の会話"],"command":"/bin/assie"}}}`
	if got := mcp.Config(map[string]mcp.ServerCommand{ServerName: MCPServer("/bin/assie", "/s", "DM の会話")}); got != want {
		t.Errorf("got %s", got)
	}
}
