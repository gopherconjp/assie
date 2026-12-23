package discordbot

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/store"
)

type fakeREST map[string]any

func (f fakeREST) RoundTrip(r *http.Request) (*http.Response, error) {
	status := http.StatusOK
	v, ok := f[r.URL.Scheme+"://"+r.URL.Host+r.URL.Path]
	if !ok {
		status = http.StatusNotFound
	}
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

func newPlaceBot(t *testing.T, cfg config.Discord, rest fakeREST) (*Bot, *store.Store) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	b, err := New(cfg, "dummy", log)
	if err != nil {
		t.Fatal(err)
	}
	b.s.Client = &http.Client{Transport: rest}
	b.s.State.User = &discordgo.User{ID: "1"}
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b.agent = agent.New(&config.Config{StateDir: dir}, st, nil, b, log)
	return b, st
}

func inbox(st *store.Store) map[string]store.Event {
	evs := map[string]store.Event{}
	st.View(func(s store.State) {
		for _, ev := range s.Inbox {
			ev.EnqueuedAt = time.Time{}
			evs[ev.ChannelID] = ev
		}
	})
	return evs
}

func TestBackfillShowsSamePlaceAsGateway(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	msgID := snowflakeAt(now)
	channels := []*discordgo.Channel{
		{ID: "10", Name: "category", Type: discordgo.ChannelTypeGuildCategory},
		{ID: "11", Name: "general", Type: discordgo.ChannelTypeGuildText, ParentID: "10"},
		{ID: "12", Name: "lobby", Type: discordgo.ChannelTypeGuildText},
	}
	threads := []*discordgo.Channel{
		{ID: "13", Name: "topic", Type: discordgo.ChannelTypeGuildPublicThread, ParentID: "11"},
	}
	rest := fakeREST{
		discordgo.EndpointGuildChannels("9"):      channels,
		discordgo.EndpointGuildActiveThreads("9"): discordgo.ThreadsList{Threads: threads},
	}
	var msgs []*discordgo.Message
	for _, ch := range slices.Concat(channels, threads) {
		ch.LastMessageID = msgID
		m := &discordgo.Message{ID: msgID, ChannelID: ch.ID, Content: "hello", Timestamp: now, Author: &discordgo.User{ID: "2", Username: "gopher"}}
		rest[discordgo.EndpointChannel(ch.ID)] = ch
		rest[discordgo.EndpointChannelMessages(ch.ID)] = []*discordgo.Message{m}
		if ch.Type != discordgo.ChannelTypeGuildCategory {
			msgs = append(msgs, m)
		}
	}
	parents := map[string]string{"11": "", "12": "", "13": "general"}

	cases := []struct {
		name             string
		channels, ignore []string
		want             []string
	}{
		{name: "all", want: []string{"11", "12", "13"}},
		{name: "only channel", channels: []string{"11"}, want: []string{"11", "13"}},
		{name: "ignore channel", ignore: []string{"11"}, want: []string{"12"}},
		{name: "only category", channels: []string{"10"}},
		{name: "ignore category", ignore: []string{"10"}, want: []string{"11", "12", "13"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Discord{GuildID: "9", Channels: c.channels, IgnoreChannels: c.ignore, BackfillHours: 1}
			backfilled, backfillStore := newPlaceBot(t, cfg, rest)
			backfilled.backfill()
			live, liveStore := newPlaceBot(t, cfg, rest)
			for _, m := range msgs {
				if err := live.enqueue(m); err != nil {
					t.Fatal(err)
				}
			}
			fromBackfill, fromGateway := inbox(backfillStore), inbox(liveStore)
			if len(fromBackfill) != len(c.want) || len(fromGateway) != len(c.want) {
				t.Fatalf("want channels %v, backfill %v, gateway %v", c.want, fromBackfill, fromGateway)
			}
			for _, id := range c.want {
				got, want := fromBackfill[id], fromGateway[id]
				if got.ParentName != parents[id] || want.ParentName != parents[id] {
					t.Errorf("channel %s: want parent %q, backfill %q, gateway %q", id, parents[id], got.ParentName, want.ParentName)
				}
				if g, w := agent.FormatEvents([]store.Event{got}), agent.FormatEvents([]store.Event{want}); g != w {
					t.Errorf("channel %s: backfill shows\n%s\ngateway shows\n%s", id, g, w)
				}
			}
		})
	}
}
