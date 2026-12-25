package turnmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/socket"
)

func listen(t *testing.T, path string) *socket.Listener {
	t.Helper()
	ln, err := socket.Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ln.Close)
	return ln
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestMCPToolsReachTheDaemonWithTheirTurn(t *testing.T) {
	t.Setenv(config.StateDirEnv, shortDir(t))
	t.Setenv("ASSIE_TURN", "k1")
	got := make(chan string, 4)
	listenOn := func(path string) {
		ln := listen(t, path)
		go func() {
			_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q json.RawMessage) (string, error) {
				got <- string(q)
				return "ok", nil
			}, slog.New(slog.DiscardHandler))
		}()
	}
	listenOn(config.ForClient().QuerySocket())
	listenOn(config.ForClient().FetchSocket())
	for _, c := range []struct {
		serve      func(context.Context, io.Reader, io.Writer) error
		call, want string
	}{
		{ServeDM, `{"name":"reply","arguments":{"dm":"102","text":"#118 は済み\n東京　です"}}`, `{"name":"reply","turn":"k1","message_id":"102","text":"#118 は済み\n東京　です"}`},
		{ServeGuest, `{"name":"fetch","arguments":{"target":"500"}}`, `{"target":"500","limit":30,"turn":"k1"}`},
		{ServeGuest, `{"name":"ask","arguments":{"question":"どれ？","options":[{"label":"a","description":"b"}],"replace":[3]}}`, `{"name":"ask","turn":"k1","text":"どれ？","options":[{"label":"a","description":"b"}],"question_ids":[3]}`},
		{ServeGuest, `{"name":"questions","arguments":{}}`, `{"name":"questions","turn":"k1"}`},
		{ServeGuest, `{"name":"withdraw","arguments":{"ids":[3]}}`, `{"name":"withdraw","turn":"k1","question_ids":[3]}`},
	} {
		var out bytes.Buffer
		in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + c.call + `}`)
		if err := c.serve(t.Context(), in, &out); err != nil || strings.Contains(out.String(), "isError") {
			t.Fatalf("%s: out=%s err=%v", c.call, out.String(), err)
		}
		if q := <-got; q != c.want {
			t.Errorf("got %s, want %s", q, c.want)
		}
	}
	t.Setenv("ASSIE_TURN", "")
	if err := ServeGuest(t.Context(), strings.NewReader(""), io.Discard); err == nil {
		t.Error("without a turn the requester is unknown")
	}
}
