package discordbot

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/socket"
)

func TestFetchGoesThroughSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "fetch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "f.sock")
	ctx := t.Context()
	b := &Bot{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ln, err := socket.Listen(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = b.ServeFetch(ctx, ln) }()
	var out bytes.Buffer
	if err := Fetch(ctx, path, "general", 10, &out); err == nil || !strings.Contains(err.Error(), "チャンネル ID") {
		t.Fatalf("want target error from daemon, got %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", info, err)
	}
}
