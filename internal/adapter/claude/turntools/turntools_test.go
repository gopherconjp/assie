package turntools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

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

func call(t *testing.T, server *sdk.Server, name, arguments string) (text string, isError bool) {
	t.Helper()
	res, err := connect(t, server).CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	content, ok := res.Content[0].(*sdk.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("%s: content=%+v", name, res.Content)
	}
	return content.Text, res.IsError
}

func Test_newServer(t *testing.T) {
	dir, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv(config.StateDirEnv, dir)
	t.Setenv("ASSIE_TURN", "k1")
	got := make(chan string, 4)
	listen := func(path string) {
		ln, err := socket.Listen(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ln.Close)
		go func() {
			_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q json.RawMessage) (string, error) {
				if strings.Contains(string(q), `"message_id":"999"`) {
					return "", errors.New("渡していない DM です")
				}
				got <- string(q)
				return "ok", nil
			}, slog.New(slog.DiscardHandler))
		}()
	}
	listen(config.ForClient().QuerySocket())
	listen(config.ForClient().FetchSocket())
	for _, c := range []struct {
		tools                 func(s *sdk.Server, turn string, paths config.Paths)
		name, arguments, want string
	}{
		{addDMTools, "reply", `{"dm":"102","text":"#118 は済み\n東京　です"}`, `{"name":"reply","turn":"k1","message_id":"102","text":"#118 は済み\n東京　です"}`},
		{addGuestTools, "fetch", `{"target":"500"}`, `{"target":"500","limit":30,"turn":"k1"}`},
		{addGuestTools, "ask", `{"question":"どれ？","options":[{"label":"a","description":"b"}],"replace":[3]}`, `{"name":"ask","turn":"k1","text":"どれ？","options":[{"label":"a","description":"b"}],"question_ids":[3]}`},
		{addGuestTools, "questions", `{}`, `{"name":"questions","turn":"k1"}`},
		{addGuestTools, "withdraw", `{"ids":[3]}`, `{"name":"withdraw","turn":"k1","question_ids":[3]}`},
	} {
		server, err := newServer("s", c.tools)
		if err != nil {
			t.Fatal(err)
		}
		if text, isError := call(t, server, c.name, c.arguments); isError {
			t.Fatalf("%s: %s", c.arguments, text)
		}
		if q := <-got; q != c.want {
			t.Errorf("got %s, want %s", q, c.want)
		}
	}
	for _, c := range []struct{ arguments, want string }{
		{`{"dm":"999","text":"a"}`, "渡していない DM です"},
		{`{"dm":"102","text":"a","channel":"5"}`, "channel"},
	} {
		server, err := newServer("s", addDMTools)
		if err != nil {
			t.Fatal(err)
		}
		if text, isError := call(t, server, "reply", c.arguments); !isError || !strings.Contains(text, c.want) {
			t.Errorf("%s: text=%s isError=%v", c.arguments, text, isError)
		}
	}
	t.Setenv("ASSIE_TURN", "")
	if _, err := newServer("s", addGuestTools); err == nil {
		t.Error("without a turn the requester is unknown")
	}
}
