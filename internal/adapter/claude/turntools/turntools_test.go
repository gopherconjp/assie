package turntools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/pkg/mcp/mcptest"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func Test_serve(t *testing.T) {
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
		serve                 func(context.Context, io.Reader, io.Writer) error
		name, arguments, want string
	}{
		{ServeDM, "reply", `{"dm":"102","text":"#118 は済み\n東京　です"}`, `{"name":"reply","turn":"k1","message_id":"102","text":"#118 は済み\n東京　です"}`},
		{ServeGuest, "fetch", `{"target":"500"}`, `{"target":"500","limit":30,"turn":"k1"}`},
		{ServeGuest, "ask", `{"question":"どれ？","options":[{"label":"a","description":"b"}],"replace":[3]}`, `{"name":"ask","turn":"k1","text":"どれ？","options":[{"label":"a","description":"b"}],"question_ids":[3]}`},
		{ServeGuest, "questions", `{}`, `{"name":"questions","turn":"k1"}`},
		{ServeGuest, "withdraw", `{"ids":[3]}`, `{"name":"withdraw","turn":"k1","question_ids":[3]}`},
	} {
		mcptest.Connect(t, c.serve).Call(t, c.name, c.arguments)
		if q := <-got; q != c.want {
			t.Errorf("got %s, want %s", q, c.want)
		}
	}
	client := mcptest.Connect(t, ServeDM)
	for _, c := range []struct{ arguments, want string }{
		{`{"dm":"999","text":"a"}`, "渡していない DM です"},
		{`{"dm":"102","text":"a","channel":"5"}`, "channel"},
	} {
		res, err := client.CallTool(t.Context(), &sdk.CallToolParams{Name: "reply", Arguments: json.RawMessage(c.arguments)})
		if err != nil {
			t.Fatalf("%s: %v", c.arguments, err)
		}
		if text, ok := res.Content[0].(*sdk.TextContent); !ok || !res.IsError || !strings.Contains(text.Text, c.want) {
			t.Errorf("%s: content=%+v isError=%v", c.arguments, res.Content[0], res.IsError)
		}
	}
	t.Setenv("ASSIE_TURN", "")
	if err := ServeGuest(t.Context(), strings.NewReader(""), io.Discard); err == nil {
		t.Error("without a turn the requester is unknown")
	}
}
