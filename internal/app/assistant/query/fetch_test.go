package query

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestFetch(t *testing.T) {
	t.Setenv(TurnEnv, "k1")
	dir, err := os.MkdirTemp("", "fetch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "f.sock")
	ln, err := socket.Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ln.Close)
	got := make(chan FetchRequest, 1)
	go func() {
		_ = socket.ServeText(t.Context(), ln, func(_ context.Context, req FetchRequest) (string, error) {
			got <- req
			return "ok", nil
		}, slog.New(slog.DiscardHandler))
	}()
	var out bytes.Buffer
	if err := Fetch(t.Context(), path, "500", 10, &out); err != nil || out.String() != "ok\n" {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	if req, want := <-got, (FetchRequest{Target: "500", Limit: 10, Turn: "k1"}); req != want {
		t.Errorf("got %+v, want %+v", req, want)
	}
}
