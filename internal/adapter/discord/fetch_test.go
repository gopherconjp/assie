package discord

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestBot_ServeFetch(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "fetch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "f.sock")
	ctx := t.Context()
	b := &Bot{log: slog.New(slog.DiscardHandler)}
	ln, err := socket.Listen(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = b.ServeFetch(ctx, ln) }()
	var out bytes.Buffer
	if err := query.Fetch(ctx, path, "general", 10, &out); err == nil || !strings.Contains(err.Error(), "チャンネル ID") {
		t.Fatalf("want target error from daemon, got %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", info, err)
	}
}

func Test_parseTarget(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, ch, msg string }{
		{"https://discord.com/channels/1/22/333", "22", "333"},
		{"https://ptb.discord.com/channels/1/22", "22", ""},
		{"22", "22", ""},
	}
	for _, c := range cases {
		ch, msg, err := parseTarget(c.in)
		if err != nil || ch != c.ch || msg != c.msg {
			t.Errorf("parseTarget(%q)=%q,%q,%v", c.in, ch, msg, err)
		}
	}
	if _, _, err := parseTarget("general; rm -rf"); err == nil {
		t.Error("want error")
	}
}

func TestBot_fetch(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	b.cfg.IgnoreChannels = []string{"501"}
	api.replies["GET /channels/500"] = `{"id":"500","name":"core","guild_id":"g"}`
	api.replies["GET /channels/501"] = `{"id":"501","guild_id":"g"}`
	api.replies["GET /channels/502"] = `{"id":"502","guild_id":"other"}`
	for target, want := range map[string]string{"501": "見張る対象", "502": "見張る対象", "503": "channel 503", "500": "messages in 500"} {
		if out, err := b.fetch(t.Context(), query.FetchRequest{Target: target, Limit: 10}); err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("%s: out=%q err=%v", target, out, err)
		}
	}
	api.replies["GET /channels/500/messages"] = messagesJSON("890")
	link := "https://discord.com/channels/1/500/880"
	for _, c := range []struct {
		target string
		limit  int
		query  string
	}{{"500", 0, "limit=1"}, {"500", 101, "limit=100"}, {link, 20, "around=880&limit=20"}} {
		api.take()
		out, err := b.fetch(t.Context(), query.FetchRequest{Target: c.target, Limit: c.limit})
		if err != nil || !strings.HasPrefix(out, "<external_event>") || !strings.Contains(out, `"id": "890"`) || !strings.Contains(out, `"author_id": "alice"`) {
			t.Errorf("out=%q err=%v", out, err)
		}
		if calls := api.take(); calls[len(calls)-1].query != c.query {
			t.Errorf("query=%q want %q", calls[len(calls)-1].query, c.query)
		}
	}
}
