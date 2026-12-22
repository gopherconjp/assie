package discordbot

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/config"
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
		if err = Fetch(ctx, socket, "general", 10, &out); err == nil || !strings.Contains(err.Error(), "頼めません") {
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchShowsLocalTime(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*60*60)
	t.Cleanup(func() { time.Local = old })

	b, err := New(config.Discord{GuildID: "1"}, "token", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	b.ctx = t.Context()
	b.s.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `[{"id":"3","channel_id":"2","content":"明日の朝に集合","timestamp":"2026-12-22T20:00:00+00:00","author":{"id":"4","username":"alice"}}]`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: "1", Channels: []*discordgo.Channel{{ID: "2", GuildID: "1", Name: "core"}}}); err != nil {
		t.Fatal(err)
	}
	out, err := b.fetch("2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"time": "12/23 05:00 +09:00"`) {
		t.Errorf("fetch must show local time: %s", out)
	}
}
