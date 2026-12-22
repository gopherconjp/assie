package discordbot

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFetchGoesThroughSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "fetch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "f.sock")
	ctx := t.Context()
	b := &Bot{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	go func() { _ = b.ServeFetch(ctx, socket) }()
	var out bytes.Buffer
	for range 50 {
		if err = Fetch(ctx, socket, "general", 10, &out); err == nil || !strings.Contains(err.Error(), "つなげません") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err == nil || !strings.Contains(err.Error(), "チャンネル ID") {
		t.Fatalf("want target error from daemon, got %v", err)
	}
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", info, err)
	}
}
