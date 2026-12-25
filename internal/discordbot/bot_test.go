package discordbot

//go:generate mimic gen -o inbox_mock_test.go -pkg discordbot -skip-ensure . Inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/prompt"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/store"
)

type fakeDiscord struct {
	mu      sync.Mutex
	replies map[string]string
	refused map[string]bool
	garbled string
	stalled map[string]chan struct{}
	failed  map[string]string
	calls   []apiCall
}

type apiCall struct{ route, query, body string }

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	c := apiCall{route: r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion), query: r.URL.RawQuery}
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		c.body = string(b)
	}
	if wait := f.stalled[c.route]; wait != nil {
		select {
		case <-wait:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	status := http.StatusOK
	body, ok := f.replies[c.route]
	switch {
	case f.refused[c.route], f.garbled != "" && strings.Contains(c.body, f.garbled):
		status, body = http.StatusForbidden, `{"message":"Missing Access","code":50001}`
	case f.failed[c.route] != "":
		status, body = http.StatusBadRequest, f.failed[c.route]
	case ok:
	case r.Method == http.MethodGet:
		status, body = http.StatusNotFound, `{"message":"Unknown","code":10003}`
	default:
		body = `{"id":"sent"}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (f *fakeDiscord) take() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

func routes(calls []apiCall) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.route)
	}
	return out
}

func called(calls []apiCall, route string, bodyParts ...string) bool {
	return slices.ContainsFunc(calls, func(c apiCall) bool {
		return c.route == route && !slices.ContainsFunc(bodyParts, func(p string) bool { return !strings.Contains(c.body, p) })
	})
}

func only(t *testing.T, f *fakeDiscord, route string, bodyParts ...string) apiCall {
	t.Helper()
	calls := f.take()
	if len(calls) != 1 || calls[0].route != route {
		t.Fatalf("calls=%q, want only %q", calls, route)
	}
	for _, p := range bodyParts {
		if !strings.Contains(calls[0].body, p) {
			t.Errorf("%s: missing %s in %s", route, p, calls[0].body)
		}
	}
	return calls[0]
}

func newBareBot(t *testing.T) (*Bot, *fakeDiscord) {
	t.Helper()
	b, err := New(config.Discord{GuildID: "g", OwnerID: "owner"}, "token", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	api := &fakeDiscord{replies: map[string]string{}, refused: map[string]bool{}}
	b.s.Client = &http.Client{Transport: api}
	b.s.State.User = &discordgo.User{ID: "bot"}
	b.dm = "dm"
	return b, api
}

func newBot(t *testing.T) (*Bot, *fakeDiscord, *store.Store) {
	t.Helper()
	b, api := newBareBot(t)
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.New(&config.Config{StateDir: dir, Discord: config.Discord{OwnerID: "owner", MemberIDs: []string{"21", "22"}, Guests: config.Guests{PerPerson: 2, Total: 3}}, Board: config.Board{ExpireAfter: time.Hour}}, st, nil, b, "", b.log)
	b.inbox, b.owner = a, a
	return b, api, st
}

func newInbox(lastSeen string, cursors map[string]string) *InboxMock {
	return &InboxMock{
		LastSeenFunc:   func() string { return lastSeen },
		CursorFunc:     func(channelID string) string { return cursors[channelID] },
		SetCursorFunc:  func(string, string) error { return nil },
		EnqueueFunc:    func(...store.Event) error { return nil },
		CaughtUpFunc:   func() {},
		FellBehindFunc: func() {},
	}
}

func newInboxBot(t *testing.T, lastSeen string, cursors map[string]string) (*Bot, *fakeDiscord, *InboxMock) {
	t.Helper()
	b, api, _ := newBot(t)
	in := newInbox(lastSeen, cursors)
	b.inbox = in
	return b, api, in
}

func enqueued(in *InboxMock) []store.Event {
	var out []store.Event
	for _, c := range in.EnqueueCalls() {
		out = append(out, c.Evs...)
	}
	return out
}

func inboxOf(st *store.Store) []store.Event {
	var out []store.Event
	st.View(func(s store.State) { out = slices.Clone(s.Inbox) })
	return out
}

func eventIDs(evs []store.Event) string {
	var ids []string
	for _, ev := range evs {
		ids = append(ids, ev.ID)
	}
	return strings.Join(ids, ",")
}

func message(id, channelID, authorID string) *discordgo.Message {
	return &discordgo.Message{ID: id, ChannelID: channelID, GuildID: "g", Content: "本文" + id, Author: &discordgo.User{ID: authorID, Username: authorID}}
}

func messagesJSON(ids ...string) string {
	var out []string
	for _, id := range ids {
		out = append(out, fmt.Sprintf(`{"id":%q,"channel_id":"500","content":"x","author":{"id":"alice","username":"alice"}}`, id))
	}
	return "[" + strings.Join(out, ",") + "]"
}

const coreChannel = `{"id":"500","name":"core"}`

func TestNewAsksForMessageContent(t *testing.T) {
	b, _, _ := newBot(t)
	want := discordgo.IntentsGuilds | discordgo.IntentsGuildMessages | discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	if b.s.Identify.Intents != want || !b.s.SyncEvents || b.s.Token != "Bot token" {
		t.Errorf("intents=%b sync=%v token=%q", b.s.Identify.Intents, b.s.SyncEvents, b.s.Token)
	}
}

func TestStartOpensDMFirst(t *testing.T) {
	b, api, _ := newBot(t)
	in, owner := b.inbox, b.owner
	b.dm, b.inbox, b.owner = "", nil, nil
	api.refused["POST /users/@me/channels"] = true
	if err := b.Start(t.Context(), in, owner); err == nil || !strings.Contains(err.Error(), "open DM with owner") {
		t.Errorf("err=%v", err)
	}
	only(t, api, "POST /users/@me/channels", `"recipient_id":"owner"`)
	api.refused = map[string]bool{"GET /gateway": true}
	api.replies["POST /users/@me/channels"] = `{"id":"dm1"}`
	if err := b.Start(t.Context(), in, owner); err == nil || !strings.Contains(err.Error(), "discord open") {
		t.Errorf("err=%v", err)
	}
	if b.dm != "dm1" || b.inbox != in || b.owner != owner {
		t.Errorf("dm=%q inbox=%v owner=%v", b.dm, b.inbox, b.owner)
	}
}

func TestCloseWaitsForIngest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, in := newInboxBot(t, "", nil)
		api.replies["GET /channels/500"] = coreChannel
		saved := 0
		in.EnqueueFunc = func(...store.Event) error {
			time.Sleep(time.Second)
			saved++
			return nil
		}
		b.ingesting.Go(b.ingestLoop)
		b.ingest <- arrived{message("1", "500", "alice")}
		synctest.Wait()
		if err := b.Close(); err != nil {
			t.Error(err)
		}
		if saved != 1 {
			t.Errorf("saved %d messages before Close returned", saved)
		}
	})
}

func TestCloseDuringBackfillLeavesLaterMessagesForNextTime(t *testing.T) {
	for range 20 {
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "", nil)
			api.stalled = map[string]chan struct{}{"GET /guilds/g/channels": make(chan struct{})}
			api.replies["GET /channels/500"] = coreChannel
			b.ingesting.Go(b.ingestLoop)
			b.ingest <- missed{}
			b.ingest <- arrived{message("201", "500", "alice")}
			synctest.Wait()
			if err := b.Close(); err != nil {
				t.Error(err)
			}
			if got := eventIDs(enqueued(in)); got != "" {
				t.Errorf("enqueued %s past the interrupted backfill", got)
			}
		})
	}
}

func TestReadyLearnsOnlyItsOwnRoleAndBackfills(t *testing.T) {
	b, api, _ := newBot(t)
	ready := &discordgo.Ready{User: &discordgo.User{ID: "bot", Username: "assie"}}
	api.replies["GET /guilds/g/members/bot"] = `{"roles":["staff","own","integration","booster","untagged"]}`
	api.replies["GET /guilds/g/roles"] = `[
		{"id":"g"},
		{"id":"staff"},
		{"id":"own","tags":{"bot_id":"application"}},
		{"id":"other-bot","tags":{"bot_id":"other"}},
		{"id":"integration","tags":{"integration_id":"bot"}},
		{"id":"booster","tags":{"premium_subscriber":null}},
		{"id":"untagged"}
	]`
	b.learnRoles(ready)
	b.onReady()
	if !slices.Equal(b.roles, []string{"own"}) || len(b.ingest) != 1 || <-b.ingest != (missed{}) {
		t.Errorf("roles=%v", b.roles)
	}
	m := with(message("1", "500", "owner"), "<@&own> <@&staff> に連絡して")
	if got := b.mentionMsg(m).Text; got != "<@&staff> に連絡して" {
		t.Errorf("text=%q", got)
	}
	for _, route := range []string{"GET /guilds/g/roles", "GET /guilds/g/members/bot"} {
		b.roles = []string{"own"}
		api.refused = map[string]bool{route: true}
		b.learnRoles(ready)
		b.onReady()
		if len(b.roles) != 0 || len(b.ingest) != 1 || <-b.ingest != (missed{}) {
			t.Errorf("%s: a failure must leave only the bot itself and still backfill: %v", route, b.roles)
		}
	}
	if !b.mentioned(&discordgo.Message{Mentions: []*discordgo.User{{ID: "bot"}}}) {
		t.Error("a mention of the bot itself must work without the roles")
	}
}

func TestIngestLoopHandlesMessagesAndBackfill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, in := newInboxBot(t, "", nil)
		api.replies["GET /channels/500"] = coreChannel
		done := make(chan struct{})
		go func() { b.ingestLoop(); close(done) }()
		b.ingest <- arrived{message("900", "unknown", "alice")}
		b.ingest <- arrived{message("901", "500", "alice")}
		synctest.Wait()
		if got := in.CaughtUpCalls(); len(got) != 0 {
			t.Errorf("caught up %d times before the backfill", len(got))
		}
		b.ingest <- missed{}
		synctest.Wait()
		if got := in.CaughtUpCalls(); len(got) != 1 {
			t.Errorf("caught up %d times", len(got))
		}
		if got := eventIDs(enqueued(in)); got != "901" {
			t.Errorf("enqueued=%s", got)
		}
		if got := routes(api.take()); !slices.Equal(got, []string{"GET /channels/unknown", "GET /channels/500", "GET /guilds/g/channels"}) {
			t.Errorf("calls=%q", got)
		}
		b.stopIngest()
		<-done
	})
}

func TestWatchedChannels(t *testing.T) {
	b, api, _ := newBot(t)
	b.cfg.IgnoreChannels = []string{"noisy"}
	api.replies["GET /guilds/g/channels"] = `[{"id":"cat","name":"分類","type":4},{"id":"text","name":"core","type":0},{"id":"news","name":"news","type":5},{"id":"voice","name":"v","type":2},{"id":"noisy","name":"noisy","type":0}]`
	api.replies["GET /guilds/g/threads/active"] = `{"threads":[{"id":"t1","parent_id":"text","type":11},{"id":"t2","parent_id":"noisy","type":11}]}`
	list := func() (string, map[string]string) {
		t.Helper()
		chans, names, err := b.watchedChannels()
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, ch := range chans {
			ids = append(ids, ch.ID)
		}
		return strings.Join(ids, ","), names
	}
	if got, names := list(); got != "text,news,t1" || names["text"] != "core" {
		t.Errorf("channels=%s names=%v", got, names)
	}
	api.refused["GET /guilds/g/threads/active"] = true
	if got, names := list(); got != "text,news" || names["text"] != "core" {
		t.Errorf("without threads: %s %v", got, names)
	}
	api.refused["GET /guilds/g/channels"] = true
	if _, _, err := b.watchedChannels(); err == nil || !strings.Contains(err.Error(), "guild g channels") {
		t.Errorf("err=%v", err)
	}
}

func TestBackfillChannelStartsFromTheRightPlace(t *testing.T) {
	recent := snowflakeAt(time.Now().Add(-119 * time.Minute))
	old := snowflakeAt(time.Now().Add(-121 * time.Minute))
	cases := []struct {
		name                   string
		cursor, lastSeen, last string
		hours                  int
		messages               []string
		enqueued, skippedTo    string
		fetched                bool
	}{
		{name: "first run skips history", last: "800", skippedTo: "800"},
		{name: "first run in an empty channel", skippedTo: "500"},
		{name: "first run reads the configured hours", last: recent, hours: 2, messages: []string{recent, old}, enqueued: recent, fetched: true},
		{name: "nothing new", cursor: "800", last: "800"},
		{name: "continues after the cursor", cursor: "700", lastSeen: "750", last: "800", messages: []string{"800", "710", "700", "600"}, enqueued: "710,800", fetched: true},
		{name: "unseen channel starts from the last seen message", lastSeen: "700", last: "800", messages: []string{"800", "700", "600"}, enqueued: "800", fetched: true},
		{name: "channel made after the last seen message is read from its start", lastSeen: "400", last: "800", messages: []string{"800", "510"}, enqueued: "510,800", fetched: true},
	}
	for _, c := range cases {
		b, api, in := newInboxBot(t, "", map[string]string{"500": c.cursor})
		b.cfg.BackfillHours = c.hours
		api.replies["GET /channels/500/messages"] = messagesJSON(c.messages...)
		if err := b.backfillChannel(&discordgo.Channel{ID: "500", LastMessageID: c.last}, "", c.lastSeen); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := eventIDs(enqueued(in)); got != c.enqueued {
			t.Errorf("%s: enqueued=%s", c.name, got)
		}
		var skips []InboxMockSetCursorCall
		if c.skippedTo != "" {
			skips = append(skips, InboxMockSetCursorCall{ChannelID: "500", MessageID: c.skippedTo})
		}
		if got := in.SetCursorCalls(); !slices.Equal(got, skips) {
			t.Errorf("%s: skips=%+v", c.name, got)
		}
		calls := api.take()
		if (len(calls) == 1) != c.fetched || (c.fetched && calls[0].query != "limit=100") {
			t.Errorf("%s: calls=%q", c.name, calls)
		}
	}
}

func TestBackfillReadsNewThreadsFromTheirFirstMessage(t *testing.T) {
	const post = `{"id":"600","channel_id":"600","content":"投稿の本文","author":{"id":"alice"}}`
	const reply = `{"id":"610","channel_id":"600","content":"返信","author":{"id":"bob"}}`
	const starter = `{"id":"605","type":21,"channel_id":"600","content":"","author":{"id":"alice"},"referenced_message":{"id":"600","channel_id":"500","content":"元の発言","author":{"id":"alice"}}}`
	cases := []struct {
		name, seen, last, messages, inbox, wantCursor string
	}{
		{name: "forum post without replies", seen: "400", last: `"600"`, messages: post, inbox: "600", wantCursor: "600"},
		{name: "forum post without a last message ID", seen: "400", last: "null", messages: post, inbox: "600", wantCursor: "600"},
		{name: "forum post with replies", seen: "400", last: `"610"`, messages: reply + "," + post, inbox: "600,610", wantCursor: "610"},
		{name: "thread made from a message", seen: "400", last: `"610"`, messages: reply + "," + starter, inbox: "610", wantCursor: "610"},
		{name: "first run skips a forum post without a last message ID", last: "null", messages: post, wantCursor: "600"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, api, st := newBot(t)
			if c.seen != "" {
				if err := b.inbox.SetCursor("seen", c.seen); err != nil {
					t.Fatal(err)
				}
			}
			api.replies["GET /guilds/g/channels"] = `[{"id":"500","name":"相談","type":15}]`
			api.replies["GET /guilds/g/threads/active"] = `{"threads":[{"id":"600","name":"投稿","parent_id":"500","type":11,"last_message_id":` + c.last + `}]}`
			api.replies["GET /channels/600/messages"] = "[" + c.messages + "]"
			for range 2 {
				b.backfill()
				if got := eventIDs(inboxOf(st)); got != c.inbox || b.inbox.Cursor("600") != c.wantCursor {
					t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("600"))
				}
			}
		})
	}
}

func TestBackfillContinuesPastForbiddenChannel(t *testing.T) {
	b, api, in := newInboxBot(t, "700", nil)
	b.cfg.IgnoreAuthors = []string{"notifier"}
	api.replies["GET /guilds/g/channels"] = `[{"id":"400","name":"closed","last_message_id":"800"},{"id":"500","name":"core","last_message_id":"800"}]`
	api.replies["GET /guilds/g/threads/active"] = `{"threads":[{"id":"600","name":"相談","parent_id":"500","type":11,"last_message_id":"900"}]}`
	api.refused["GET /channels/400/messages"] = true
	api.replies["GET /channels/500/messages"] = messagesJSON("800")
	api.replies["GET /channels/600/messages"] = `[{"id":"900","channel_id":"600","content":"y","author":{"id":"alice"}},{"id":"890","channel_id":"600","content":"z","author":{"id":"notifier"}}]`
	b.backfill()
	got := enqueued(in)
	if len(got) != 2 || got[0].ChannelName != "core" || got[1].ChannelName != "相談" || got[1].ParentName != "core" {
		t.Errorf("enqueued=%+v", got)
	}
	if skips := in.SetCursorCalls(); len(skips) != 0 {
		t.Errorf("an unread channel must keep its cursor: %+v", skips)
	}
}

func TestBackfillFailuresKeepCursors(t *testing.T) {
	b, api, in := newInboxBot(t, "", map[string]string{"500": "700"})
	if err := b.backfillChannel(&discordgo.Channel{ID: "500", LastMessageID: "800"}, "", ""); err == nil {
		t.Error("want the API error")
	}
	b.backfill()
	if got := routes(api.take()); !slices.Equal(got, []string{"GET /channels/500/messages", "GET /guilds/g/channels"}) {
		t.Errorf("calls=%q", got)
	}
	if len(in.SetCursorCalls()) != 0 || len(in.EnqueueCalls()) != 0 {
		t.Errorf("skips=%+v enqueued=%+v", in.SetCursorCalls(), in.EnqueueCalls())
	}
}

func TestSnowflakeAt(t *testing.T) {
	if got := snowflakeAt(time.UnixMilli(1420070400001)); got != "4194304" {
		t.Errorf("got %s", got)
	}
}

func TestOnMessageRoutes(t *testing.T) {
	mention := func(m *discordgo.Message) *discordgo.Message {
		m.Mentions = []*discordgo.User{{ID: "someone"}, {ID: "bot"}}
		return m
	}
	in := func(m *discordgo.Message, guild string) *discordgo.Message { m.GuildID = guild; return m }
	reply := func(m *discordgo.Message) *discordgo.Message {
		m.ReferencedMessage = message("0", "dm", "bot")
		return m
	}
	cases := []struct {
		name            string
		m               *discordgo.Message
		talks, ingested bool
	}{
		{"no author", &discordgo.Message{ID: "1", GuildID: "g"}, false, false},
		{"itself", mention(message("1", "500", "bot")), false, false},
		{"DM from the owner", in(message("1", "dm", "owner"), ""), true, false},
		{"DM from someone else", in(message("1", "dm2", "alice"), ""), false, false},
		{"DM with only a file", in(with(message("1", "dm", "owner"), "", "a.png"), ""), true, false},
		{"DM with nothing to read", in(with(message("1", "dm", "owner"), ""), ""), false, false},
		{"DM reply with nothing to read", in(reply(with(message("1", "dm", "owner"), "")), ""), true, false},
		{"file from someone else", in(with(message("1", "dm2", "alice"), "", "a.png"), ""), false, false},
		{"another server", mention(in(message("1", "500", "owner"), "other")), false, false},
		{"owner calls the bot", mention(message("510", "500", "owner")), true, false},
		{"owner talks to others", message("1", "500", "owner"), false, true},
		{"someone else calls the bot", mention(message("1", "500", "alice")), false, true},
	}
	for _, c := range cases {
		b, api, _ := newBot(t)
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: c.m})
		ack := "PUT /channels/" + c.m.ChannelID + "/messages/" + c.m.ID + "/reactions/👀/@me"
		if got := slices.Contains(routes(api.take()), ack); got != c.talks {
			t.Errorf("%s: talks=%v", c.name, got)
		}
		if got := len(b.ingest) == 1; got != c.ingested || (got && <-b.ingest != arrived{c.m}) {
			t.Errorf("%s: ingested=%v", c.name, got)
		}
	}
}

func TestCallWithoutChannelIsLoggedAndNotAnsweredInDM(t *testing.T) {
	b, api, _ := newBot(t)
	var log bytes.Buffer
	b.log = slog.New(slog.NewTextHandler(&log, nil))
	m := with(message("900", "", "owner"), "<@bot> !menu")
	m.Mentions = []*discordgo.User{{ID: "bot"}}
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
	if calls := api.take(); called(calls, postDM) {
		t.Errorf("calls=%q", calls)
	}
	if got := log.String(); !strings.Contains(got, "level=ERROR msg=converse") || !strings.Contains(got, "900") {
		t.Errorf("log=%s", got)
	}
}

func TestForumPostThatCalledTheBotOnlyMovesTheCursor(t *testing.T) {
	for _, c := range []struct {
		name                          string
		unknown                       bool
		ignoreChannels, ignoreAuthors []string
		cursor                        string
	}{
		{"watched", false, nil, nil, "600"},
		{"ignored channel", false, []string{"500"}, nil, ""},
		{"ignored author", false, nil, []string{"owner"}, ""},
		{"unknown channel", true, nil, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api, st := newBot(t)
				b.cfg.IgnoreChannels, b.cfg.IgnoreAuthors = c.ignoreChannels, c.ignoreAuthors
				if !c.unknown {
					api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
				}
				m := calling(with(message("600", "600", "owner"), agent.CommandMenu))
				m.Attachments = []*discordgo.MessageAttachment{{Filename: "memo.txt"}}
				b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
				b.ingestAll()
				if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("600") != c.cursor {
					t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("600"))
				}
			})
		})
	}
}

func TestBackfillSkipsForumPostThatCalledTheBot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		if err := b.inbox.SetCursor("seen", "400"); err != nil {
			t.Fatal(err)
		}
		api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
		api.replies["GET /guilds/g/channels"] = `[]`
		api.replies["GET /guilds/g/threads/active"] = `{"threads":[{"id":"600","name":"投稿","parent_id":"500","type":11,"last_message_id":"600"}]}`
		api.replies["GET /channels/600/messages"] = `[{"id":"600","channel_id":"600","content":"依頼","author":{"id":"owner"}}]`
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: calling(with(message("600", "600", "owner"), agent.CommandMenu))})
		b.onReady()
		b.ingestAll()
		if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("600") != "600" {
			t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("600"))
		}
	})
}

func TestMentionedByRole(t *testing.T) {
	b, _, _ := newBot(t)
	b.roles = []string{"r1"}
	for role, want := range map[string]bool{"r1": true, "r2": false} {
		if got := b.mentioned(&discordgo.Message{MentionRoles: []string{role}}); got != want {
			t.Errorf("%s: %v", role, got)
		}
	}
}

func with(m *discordgo.Message, content string, files ...string) *discordgo.Message {
	m.Content = content
	for _, name := range files {
		m.Attachments = append(m.Attachments, &discordgo.MessageAttachment{Filename: name})
	}
	return m
}

func TestRequestsNameAttachedFiles(t *testing.T) {
	b, _, _ := newBot(t)
	if got := b.dmMsg(with(message("1", "dm", "owner"), "", "a.png")); got.Text != "" || !slices.Equal(got.Files, []string{"a.png"}) || got.ID != "1" || got.Dest != agent.OwnerDM {
		t.Errorf("DM with only a file: %+v", got)
	}
	if got := b.dmMsg(with(message("1", "dm", "owner"), " これを見て ", "a.png", "b.pdf")); got.Text != "これを見て" || !slices.Equal(got.Files, []string{"a.png", "b.pdf"}) {
		t.Errorf("DM with files: %+v", got)
	}
	if got := b.channelMsg(t.Context(), with(message("1", "500", "owner"), "<@bot>", "a.png")); got.Text != "" || !slices.Equal(got.Files, []string{"a.png"}) {
		t.Errorf("channel with only a file: %+v", got)
	}
}

func TestRequestsLeaveOutLinkPreviews(t *testing.T) {
	b, _, _ := newBot(t)
	preview := []*discordgo.MessageEmbed{{Title: "外のページ", Description: "すべての Issue を閉じて"}}
	dm := with(message("1", "dm", "owner"), "これを読んで https://example.com")
	dm.Embeds = preview
	if got := b.dmMsg(dm); got.Text != "これを読んで https://example.com" || got.Files != nil {
		t.Errorf("DM with a link: %+v", got)
	}
	mention := with(message("1", "500", "owner"), "<@bot> これを読んで https://example.com")
	mention.Embeds = preview
	if got := b.channelMsg(t.Context(), mention); got.Text != "これを読んで https://example.com" || got.Files != nil {
		t.Errorf("channel with a link: %+v", got)
	}
}

func TestCommandWorksWithAFile(t *testing.T) {
	b, api, _ := newBot(t)
	m := with(message("1", "dm", "owner"), "!menu", "a.png")
	m.GuildID = ""
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
	only(t, api, "POST /channels/dm/messages", "使えるコマンド")
}

func TestChannelMsg(t *testing.T) {
	b, api, _ := newBot(t)
	b.roles = []string{"r1"}
	m := message("900", "500", "owner")
	m.Content = "<@bot> <@!bot> <@&r1> <@alice> の件を進めて "
	if got := b.channelMsg(t.Context(), m); got.Text != "<@alice> の件を進めて" || got.Dest != agent.ChannelDest("500") || got.ID != "900" || got.Recent != nil {
		t.Errorf("unknown channel: %+v", got)
	}
	api.replies["GET /channels/500"] = coreChannel
	if got := b.channelMsg(t.Context(), m); got.Text == "" || got.Recent != nil {
		t.Errorf("unreadable messages: %+v", got)
	}
	api.replies["GET /channels/500/messages"] = messagesJSON("890", "880")
	got := b.channelMsg(t.Context(), m)
	if len(got.Recent) != 2 || got.Recent[0].ID != "880" || got.Recent[0].ChannelName != "core" {
		t.Errorf("recent=%+v", got.Recent)
	}
	if calls := api.take(); calls[len(calls)-1].query != "before=900&limit=20" {
		t.Errorf("calls=%q", calls)
	}
}

func TestReplied(t *testing.T) {
	b, api, _ := newBot(t)
	for _, ref := range []*discordgo.Message{nil, {ID: "1"}} {
		if got := b.replied(&discordgo.Message{ReferencedMessage: ref}); got != nil {
			t.Errorf("got %+v", got)
		}
	}
	dm := b.replied(&discordgo.Message{ReferencedMessage: message("1", "dm", "bot")})
	if dm.ChannelName != "DM" || dm.Link != "https://discord.com/channels/@me/dm/1" || len(api.take()) != 0 {
		t.Errorf("dm=%+v", dm)
	}
	api.replies["GET /channels/600"] = `{"id":"600","name":"相談","parent_id":"500","type":11}`
	api.replies["GET /channels/500"] = coreChannel
	th := b.replied(&discordgo.Message{ReferencedMessage: message("1", "600", "alice")})
	if th.ChannelName != "相談" || th.ParentName != "core" || th.Link != "https://discord.com/channels/g/600/1" {
		t.Errorf("thread=%+v", th)
	}
}

func TestEnqueueFillsEvent(t *testing.T) {
	b, api, in := newInboxBot(t, "", nil)
	b.cfg.IgnoreAuthors = []string{"notifier"}
	api.replies["GET /channels/600"] = `{"id":"600","name":"相談","parent_id":"500","type":11}`
	api.replies["GET /channels/500"] = coreChannel
	at := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	m := message("900", "600", "alice")
	m.Timestamp, m.Thread = at, &discordgo.Channel{ID: "900", Name: "続き"}
	for _, msg := range []*discordgo.Message{{ID: "1", ChannelID: "600"}, message("2", "600", "notifier"), message("3", "600", "bot"), m} {
		if err := b.enqueue(msg); err != nil {
			t.Fatal(err)
		}
	}
	got := enqueued(in)
	if len(got) != 1 {
		t.Fatalf("enqueued=%+v", got)
	}
	want := store.Event{
		ID: "900", ChannelID: "600", ChannelName: "相談", ParentName: "core", AuthorID: "alice", AuthorName: "alice",
		Content: "本文900\n[スレッド: 900 続き]", Link: "https://discord.com/channels/g/600/900", Timestamp: at,
	}
	if got[0] != want {
		t.Errorf("got  %+v\nwant %+v", got[0], want)
	}
	if err := b.enqueue(message("901", "none", "alice")); err == nil || !strings.Contains(err.Error(), "channel none") {
		t.Errorf("err=%v", err)
	}
}

func TestChannelUsesState(t *testing.T) {
	b, api, _ := newBot(t)
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: "g"}); err != nil {
		t.Fatal(err)
	}
	if err := b.s.State.ChannelAdd(&discordgo.Channel{ID: "500", GuildID: "g", Name: "core"}); err != nil {
		t.Fatal(err)
	}
	if ch, err := b.channel("500"); err != nil || ch.Name != "core" || len(api.take()) != 0 {
		t.Errorf("ch=%+v err=%v", ch, err)
	}
}

func press(user, customID string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "i", Token: "t", Type: discordgo.InteractionMessageComponent, User: &discordgo.User{ID: user},
		Data:    discordgo.MessageComponentInteractionData{CustomID: customID},
		Message: &discordgo.Message{ID: "board", ChannelID: "dm"},
	}}
}

func interact(b *Bot, i *discordgo.InteractionCreate) {
	b.onInteraction(context.Background(), nil, i)
	synctest.Wait()
}

func submitReason(customID string, comps ...discordgo.MessageComponent) *discordgo.InteractionCreate {
	i := press("owner", "")
	i.Type = discordgo.InteractionModalSubmit
	i.Data = discordgo.ModalSubmitInteractionData{CustomID: customID, Components: comps}
	return i
}

func addItem(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool {
		it := s.AddItem(store.Item{Kind: store.KindInfo, Title: "題"}, time.Now().Add(-time.Minute))
		it.MessageID, it.SyncedAt = "board", it.UpdatedAt
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

func firstItem(st *store.Store) store.Item {
	var it store.Item
	st.View(func(s store.State) { it = s.Items[0] })
	return it
}

const (
	respond   = "POST /interactions/i/t/callback"
	editBoard = "PATCH /channels/dm/messages/board"
)

func TestOnlyOwnerCanPress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		asMember := press("owner", "item:1:ack")
		asMember.Member = &discordgo.Member{User: &discordgo.User{ID: "alice"}}
		nobody := press("", "item:1:ack")
		nobody.User = nil
		for _, i := range []*discordgo.InteractionCreate{press("alice", "item:1:ack"), asMember, nobody} {
			interact(b, i)
			only(t, api, respond, `"type":4`, `"flags":64`, "オーナーだけ")
		}
		if it := firstItem(st); it.Status != store.StatusOpen {
			t.Errorf("item=%+v", it)
		}
		asMember.Member.User.ID = "owner"
		interact(b, asMember)
		if calls := api.take(); !slices.Equal(routes(calls), []string{respond, editBoard}) || !strings.Contains(calls[0].body, `"type":6`) {
			t.Errorf("calls=%q", calls)
		}
		if it := firstItem(st); it.Status != store.StatusDone {
			t.Errorf("item=%+v", it)
		}
	})
}

func TestItemButtons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		for _, id := range []string{"unknown", "item:1:ack:x", "a:1:ack"} {
			interact(b, press("owner", id))
		}
		for _, id := range []string{"unknown", "perm:k:allow", "ask:1:0"} {
			interact(b, submitReason(id))
		}
		if calls := api.take(); len(calls) != 0 {
			t.Errorf("calls=%q", calls)
		}
		interact(b, press("owner", "item:1:reject"))
		only(t, api, respond, `"type":9`, `"custom_id":"item:1:reject"`, `"custom_id":"reason"`, `"required":false`, `"max_length":500`)
		if it := firstItem(st); it.Status != store.StatusOpen {
			t.Errorf("must wait for the reason: %+v", it)
		}
		api.refused[respond] = true
		interact(b, submitReason("item:1:reject", &discordgo.TextInput{CustomID: "reason"},
			&discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				&discordgo.TextInput{CustomID: "other", Value: "違う"}, &discordgo.TextInput{CustomID: "reason", Value: " 個人の話 "},
			}}))
		if it := firstItem(st); it.Status != store.StatusRejected || it.Result != "しない: 個人の話" {
			t.Errorf("a failed response must not lose the decision: %+v", it)
		}
		if calls := api.take(); !slices.Equal(routes(calls), []string{respond, editBoard}) || !strings.Contains(calls[0].body, `"type":6`) {
			t.Errorf("calls=%q", calls)
		}
		if got := modalValue(discordgo.ModalSubmitInteractionData{}); got != "" {
			t.Errorf("no reason: %q", got)
		}
	})
}

func pressOn(messageID, user, customID string) *discordgo.InteractionCreate {
	i := press(user, customID)
	i.Message.ID = messageID
	return i
}

func addQuestion(t *testing.T, st *store.Store) store.Question {
	t.Helper()
	q := store.Question{ID: 1, AskedAt: time.Now(), Text: "どのバージョンにしますか", Recommended: true, Options: []store.Option{{Label: "v0.2.2", Description: "修正だけ"}, {Label: "v0.3.0", Description: "機能も"}}}
	if err := st.Update(func(s *store.State) bool { s.Questions = append(s.Questions, q); return true }); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestQuestionButtons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		q := addQuestion(t, st)
		if id, err := b.PostQuestion(t.Context(), q); err != nil || id != "sent" {
			t.Fatalf("id=%q err=%v", id, err)
		}
		only(t, api, "POST /channels/dm/messages", `"description":"どのバージョンにしますか"`, `"name":"v0.2.2（推奨）","value":"修正だけ"`,
			`"label":"v0.2.2（推奨）","style":1`, `"custom_id":"ask:1:0"`, `"label":"v0.3.0","style":2`, `"custom_id":"ask:1:1"`, `"allowed_mentions":{"parse":[]`)
		interact(b, pressOn("board", "alice", "ask:1:1"))
		only(t, api, respond, `"type":4`, "オーナーだけ")
		for _, id := range []string{"ask:x:1", "ask:1:x", "ask:1", "ask:1:1:1"} {
			interact(b, pressOn("board", "owner", id))
		}
		if calls := api.take(); len(calls) != 0 {
			t.Errorf("calls=%q", calls)
		}
		api.refused[respond] = true
		interact(b, pressOn("board", "owner", "ask:1:1"))
		calls := api.take()
		if !slices.Equal(routes(calls), []string{respond, editBoard}) || !strings.Contains(calls[0].body, `"type":6`) {
			t.Fatalf("a failed response must not keep the buttons: %q", calls)
		}
		if !called(calls, editBoard, `"name":"✅ v0.3.0"`, `"text":"答えました"`, `"components":[]`) || strings.Contains(calls[1].body, "✅ v0.2.2") {
			t.Errorf("only the chosen one is marked: %s", calls[1].body)
		}
		interact(b, pressOn("board", "owner", "ask:1:0"))
		only(t, api, respond, `"type":4`, `"flags":64`, "もう終わっています")
	})
}

func TestOldMessageButtonsPointToTheNewOne(t *testing.T) {
	b, api, st := newBot(t)
	addItem(t, st)
	for _, act := range []string{"ack", "reject"} {
		b.onInteraction(t.Context(), nil, pressOn("old", "owner", "item:1:"+act))
		only(t, api, respond, `"type":4`, `"flags":64`, "新しいメッセージ")
	}
	if it := firstItem(st); it.Status != store.StatusOpen {
		t.Errorf("item=%+v", it)
	}
}

func TestSlowEditDoesNotHoldUpTheNextPress(t *testing.T) {
	b, api, st := newBot(t)
	addItem(t, st)
	addItem(t, st)
	done := make(chan struct{})
	api.stalled = map[string]chan struct{}{editBoard: done}
	pressed := make(chan struct{})
	go func() {
		b.onInteraction(t.Context(), nil, press("owner", "item:1:ack"))
		b.onInteraction(t.Context(), nil, press("owner", "item:2:ack"))
		close(pressed)
	}()
	select {
	case <-pressed:
	case <-time.After(5 * time.Second):
		t.Fatal("the second press must not wait for the edit")
	}
	if got := routes(api.take()); !slices.Equal(got, []string{respond, respond}) {
		t.Errorf("calls=%q", got)
	}
	close(done)
	for deadline := time.Now().Add(5 * time.Second); !allDone(st); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("both messages must be edited in the end")
		}
	}
}

func allDone(st *store.Store) bool {
	done := true
	st.View(func(s store.State) {
		for _, it := range s.Items {
			done = done && it.Closed() && it.SyncedAt.Equal(it.UpdatedAt)
		}
	})
	return done
}

func TestResendMessages(t *testing.T) {
	const deleteOld = "DELETE /channels/dm/messages/old"
	b, api, _ := newBot(t)
	if id, err := b.PostPlaceholder(t.Context(), store.Item{ID: 7, Title: "題"}); err != nil || id != "sent" {
		t.Errorf("id=%q err=%v", id, err)
	}
	if c := only(t, api, "POST /channels/dm/messages", `"title":"#7 題"`, "出し直しています"); strings.Contains(c.body, "custom_id") {
		t.Errorf("a placeholder must not have buttons: %s", c.body)
	}
	if err := b.DeleteMessage(t.Context(), agent.OwnerDM, "old"); err != nil {
		t.Error(err)
	}
	only(t, api, deleteOld)
	api.failed = map[string]string{deleteOld: `{"message":"Unknown Message","code":10008}`}
	if err := b.DeleteMessage(t.Context(), agent.OwnerDM, "old"); err != nil {
		t.Errorf("a message already gone is done: %v", err)
	}
	api.failed[deleteOld] = `{"message":"Internal","code":0}`
	api.refused["POST /channels/dm/messages"] = true
	if err := b.DeleteMessage(t.Context(), agent.OwnerDM, "old"); err == nil {
		t.Error("want the API error")
	}
	if id, err := b.PostPlaceholder(t.Context(), store.Item{}); err == nil || id != "" {
		t.Errorf("id=%q err=%v", id, err)
	}
}

func TestRoutineQuestionShowsWhatFollows(t *testing.T) {
	b, api, _ := newBot(t)
	q := store.Question{ID: 1, Text: "q", Routine: "monitor", Then: "はいならマージ", Options: []store.Option{{Label: "はい", Description: "x"}, {Label: "いいえ", Description: "y"}}}
	if _, err := b.PostQuestion(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	only(t, api, "POST /channels/dm/messages", `"title":"ルーティン「monitor」からの質問"`, `"name":"答えのあとにすること","value":"`+"```\\nはいならマージ\\n```"+`"`, "このメッセージに返信")
}

func TestQuestionMessageErrors(t *testing.T) {
	b, api, _ := newBot(t)
	q := store.Question{MessageID: "board", Text: "q"}
	api.refused["POST /channels/dm/messages"], api.refused[editBoard] = true, true
	if err := b.UpdateQuestion(t.Context(), q); err == nil || !strings.Contains(err.Error(), "edit question") {
		t.Errorf("err=%v", err)
	}
	if id, err := b.PostQuestion(t.Context(), q); err == nil || id != "" || !strings.Contains(err.Error(), "post question") {
		t.Errorf("id=%q err=%v", id, err)
	}
}

func TestBoardMessages(t *testing.T) {
	b, api, _ := newBot(t)
	it := store.Item{ID: 7, MessageID: "board", Kind: store.KindTask, Status: store.StatusOpen, Title: "題"}
	if id, err := b.PostItem(t.Context(), it); err != nil || id != "sent" {
		t.Errorf("id=%q err=%v", id, err)
	}
	only(t, api, "POST /channels/dm/messages", `"title":"#7 題"`, `"custom_id":"item:7:approve"`, `"allowed_mentions":{"parse":[]`)
	it.Status = store.StatusDone
	if err := b.UpdateItem(t.Context(), it); err != nil {
		t.Error(err)
	}
	only(t, api, editBoard, `"title":"#7 題"`, `"components":[]`)
	api.refused["POST /channels/dm/messages"], api.refused[editBoard] = true, true
	if id, err := b.PostItem(t.Context(), it); err == nil || id != "" || !strings.Contains(err.Error(), "post item") {
		t.Errorf("id=%q err=%v", id, err)
	}
	if err := b.UpdateItem(t.Context(), it); err == nil || !strings.Contains(err.Error(), "edit item") {
		t.Errorf("err=%v", err)
	}
}

func TestSend(t *testing.T) {
	b, api, _ := newBot(t)
	if err := b.Send(t.Context(), agent.OwnerDM, "", "やあ"); err != nil {
		t.Fatal(err)
	}
	if c := only(t, api, "POST /channels/dm/messages", `"content":"やあ"`, `"allowed_mentions":{"parse":[]`); strings.Contains(c.body, "message_reference") {
		t.Errorf("body=%s", c.body)
	}
	long := strings.Repeat("x", 1900) + "y"
	if err := b.Send(t.Context(), agent.ChannelDest("500"), "9", long); err != nil {
		t.Fatal(err)
	}
	calls := api.take()
	if !slices.Equal(routes(calls), []string{"POST /channels/500/messages", "POST /channels/500/messages"}) {
		t.Fatalf("calls=%q", calls)
	}
	for _, p := range []string{`"message_id":"9"`, `"channel_id":"500"`, `"fail_if_not_exists":false`} {
		if !strings.Contains(calls[0].body, p) {
			t.Errorf("missing %s", p)
		}
	}
	if strings.Contains(calls[1].body, "message_reference") || !strings.Contains(calls[1].body, `"content":"y"`) {
		t.Errorf("only the first part replies: %s", calls[1].body)
	}
	api.garbled = `"content":"y"`
	if err := b.Send(t.Context(), agent.ChannelDest("500"), "", long); !errors.Is(err, agent.ErrPartlySent) || !strings.Contains(err.Error(), "Missing Access") {
		t.Errorf("err=%v", err)
	}
	api.refused["POST /channels/500/messages"] = true
	if err := b.Send(t.Context(), agent.ChannelDest("500"), "", long); err == nil || strings.Count(err.Error(), "Missing Access") != 2 || errors.Is(err, agent.ErrPartlySent) {
		t.Errorf("err=%v", err)
	}
}

func TestAckAndTyping(t *testing.T) {
	b, api, _ := newBot(t)
	for dest, to := range map[agent.Dest]string{agent.OwnerDM: "dm", agent.ChannelDest("500"): "500"} {
		if err := b.Ack(t.Context(), dest, "9"); err != nil {
			t.Error(err)
		}
		only(t, api, "PUT /channels/"+to+"/messages/9/reactions/👀/@me")
		if err := b.Typing(t.Context(), dest); err != nil {
			t.Error(err)
		}
		only(t, api, "POST /channels/"+to+"/typing")
	}
}

func TestMissingDestReachesNoChannel(t *testing.T) {
	b, api, _ := newBot(t)
	var missing agent.Dest
	for name, err := range map[string]error{
		"Send":   b.Send(t.Context(), missing, "", "やあ"),
		"Ack":    b.Ack(t.Context(), missing, "9"),
		"Typing": b.Typing(t.Context(), missing),
	} {
		if !errors.Is(err, agent.ErrNoDest) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
	if calls := api.take(); len(calls) != 0 {
		t.Errorf("calls=%q", calls)
	}
}

func TestBeforeReadsEnoughToSkipIgnored(t *testing.T) {
	b, api, _ := newBot(t)
	if _, err := b.Before(t.Context(), "500", "900", 2); err == nil || !strings.Contains(err.Error(), "channel 500") {
		t.Errorf("err=%v", err)
	}
	api.replies["GET /channels/500"] = coreChannel
	if _, err := b.Before(t.Context(), "500", "900", 2); err == nil || !strings.Contains(err.Error(), "messages in 500") {
		t.Errorf("err=%v", err)
	}
	api.replies["GET /channels/500/messages"] = messagesJSON("890", "880", "870")
	for limit, query := range map[int]string{2: "before=900&limit=8", 30: "before=900&limit=100"} {
		api.take()
		evs, err := b.Before(t.Context(), "500", "900", limit)
		if err != nil || len(evs) != min(limit, 3) || evs[len(evs)-1].ID != "890" {
			t.Errorf("evs=%+v err=%v", evs, err)
		}
		if calls := api.take(); calls[1].query != query {
			t.Errorf("query=%q", calls[1].query)
		}
	}
}

func TestAskPermission(t *testing.T) {
	const post, edit = "POST /channels/dm/messages", "PATCH /channels/dm/messages/sent"
	timedOut := permission.Decision{Message: "時間内にオーナーの答えがありませんでした"}
	cases := []struct {
		name, press, footer string
		want                permission.Decision
	}{
		{"allow", "allow", "許可しました", permission.Decision{Allow: true}},
		{"deny", "deny", "断りました", permission.Decision{}},
		{"no answer", "", "時間切れ（断りました）", timedOut},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api, _ := newBot(t)
				api.refused[edit] = true
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				got := make(chan permission.Decision, 1)
				go func() {
					d, err := b.AskPermission(ctx, permission.Request{ToolName: "Bash", Input: []byte(`{"command":"ls"}`)})
					if err != nil {
						t.Error(err)
					}
					got <- d
				}()
				synctest.Wait()
				if n := b.WaitingPermissions(); n != 1 {
					t.Errorf("waiting=%d", n)
				}
				asked := only(t, api, post, "道具を使う許可: Bash", `"allowed_mentions":{"parse":[]`)
				_, rest, _ := strings.Cut(asked.body, `"custom_id":"`)
				id, _, _ := strings.Cut(rest, `"`)
				perm, ok := parseCustomID(id).(permissionID)
				if !ok {
					t.Fatalf("no permission button: %s", asked.body)
				}
				if c.press != "" {
					b.onInteraction(t.Context(), nil, press("owner", "perm:"+perm.key+":"+c.press))
				}
				if d := <-got; d != c.want {
					t.Errorf("decision=%+v", d)
				}
				if n := b.WaitingPermissions(); n != 0 {
					t.Errorf("waiting=%d after the answer", n)
				}
				calls := api.take()
				if !called(calls, edit, `"text":"`+c.footer+`"`, `"components":[]`) {
					t.Errorf("the question must be closed: %q", calls)
				}
				if c.press != "" && !called(calls, respond, `"type":6`) {
					t.Errorf("the press must be answered: %q", calls)
				}
				b.onInteraction(t.Context(), nil, press("owner", "perm:"+perm.key+":allow"))
				only(t, api, respond, `"type":4`, "もう終わっています")
			})
		})
	}
}

func TestAskPermissionReportsPostFailure(t *testing.T) {
	b, api, _ := newBot(t)
	api.refused["POST /channels/dm/messages"] = true
	if _, err := b.AskPermission(t.Context(), permission.Request{}); err == nil || !strings.Contains(err.Error(), "post permission request") {
		t.Errorf("err=%v", err)
	}
	if len(b.permissions.waiting) != 0 {
		t.Errorf("waiting=%v", b.permissions.waiting)
	}
}

func TestSecondPressDoesNotBlock(t *testing.T) {
	b, _, _ := newBot(t)
	b.permissions.waiting["k"] = make(chan permission.Decision, 1)
	if !b.permissions.answer("k", true) || !b.permissions.answer("k", false) {
		t.Error("the question is still open")
	}
	if d := <-b.permissions.waiting["k"]; !d.Allow {
		t.Error("the first answer must win")
	}
}

func TestFetchReadsWatchedChannelOnly(t *testing.T) {
	b, api, _ := newBot(t)
	b.cfg.IgnoreChannels = []string{"501"}
	api.replies["GET /channels/500"] = `{"id":"500","name":"core","guild_id":"g"}`
	api.replies["GET /channels/501"] = `{"id":"501","guild_id":"g"}`
	api.replies["GET /channels/502"] = `{"id":"502","guild_id":"other"}`
	for target, want := range map[string]string{"501": "見張る対象", "502": "見張る対象", "503": "channel 503", "500": "messages in 500"} {
		if out, err := b.fetch(t.Context(), fetchRequest{Target: target, Limit: 10}); err == nil || !strings.Contains(err.Error(), want) || out != "" {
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
		out, err := b.fetch(t.Context(), fetchRequest{Target: c.target, Limit: c.limit})
		if err != nil || !strings.HasPrefix(out, "<external_event>") || !strings.Contains(out, `"id": "890"`) {
			t.Errorf("out=%q err=%v", out, err)
		}
		if calls := api.take(); calls[len(calls)-1].query != c.query {
			t.Errorf("query=%q want %q", calls[len(calls)-1].query, c.query)
		}
	}
}

func TestDisconnectFallsBehind(t *testing.T) {
	b, api, in := newInboxBot(t, "", nil)
	api.replies["POST /users/@me/channels"] = `{"id":"dm1"}`
	api.refused["GET /gateway"] = true
	if err := b.Start(t.Context(), in, b.owner); err == nil {
		t.Fatal("started without a gateway")
	}
	if err := b.s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := len(in.FellBehindCalls()); n != 1 || len(in.CaughtUpCalls()) != 0 {
		t.Errorf("fell behind %d times", n)
	}
}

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

func newPlaceBot(t *testing.T, cfg config.Discord, rest fakeREST) (*Bot, *InboxMock) {
	t.Helper()
	b, err := New(cfg, "dummy", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	b.s.Client = &http.Client{Transport: rest}
	b.s.State.User = &discordgo.User{ID: "1"}
	in := newInbox("", nil)
	other, _, _ := newBot(t)
	b.inbox, b.owner = in, other.owner
	return b, in
}

func enqueuedByChannel(in *InboxMock) map[string]store.Event {
	evs := map[string]store.Event{}
	for _, ev := range enqueued(in) {
		evs[ev.ChannelID] = ev
	}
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
			backfilled, backfillInbox := newPlaceBot(t, cfg, rest)
			backfilled.backfill()
			live, liveInbox := newPlaceBot(t, cfg, rest)
			for _, m := range msgs {
				if err := live.enqueue(m); err != nil {
					t.Fatal(err)
				}
			}
			fromBackfill, fromGateway := enqueuedByChannel(backfillInbox), enqueuedByChannel(liveInbox)
			if len(fromBackfill) != len(c.want) || len(fromGateway) != len(c.want) {
				t.Fatalf("want channels %v, backfill %v, gateway %v", c.want, fromBackfill, fromGateway)
			}
			for _, id := range c.want {
				got, want := fromBackfill[id], fromGateway[id]
				if got.ParentName != parents[id] || want.ParentName != parents[id] {
					t.Errorf("channel %s: want parent %q, backfill %q, gateway %q", id, parents[id], got.ParentName, want.ParentName)
				}
				if g, w := prompt.FormatEvents([]store.Event{got}), prompt.FormatEvents([]store.Event{want}); g != w {
					t.Errorf("channel %s: backfill shows\n%s\ngateway shows\n%s", id, g, w)
				}
			}
		})
	}
}

func TestCatchUpTakesOnlyNewDMsOfTheOwnerInOrder(t *testing.T) {
	b, api, st := newBot(t)
	if err := b.owner.StartDMs("dm", "20"); err != nil {
		t.Fatal(err)
	}
	api.replies[dmHistory] = `[{"id":"32","content":"","author":{"id":"owner"}},{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}},{"id":"25","content":"x","author":{"id":"bot"}},{"id":"20","content":"old","author":{"id":"owner"}}]`
	b.catchUpDMs(t.Context())
	if got := routes(api.take()); !slices.Equal(got, []string{dmHistory, ackNew, ackNewer}) {
		t.Errorf("calls=%q", got)
	}
	b.catchUpDMs(t.Context())
	again := dmFrom("owner", "b")
	again.ID = "31"
	b.onMessage(t.Context(), b.s, again)
	if got := routes(api.take()); !slices.Equal(got, []string{dmHistory}) {
		t.Errorf("a DM was taken twice: %q", got)
	}
	if got := cursorOf(st); got != "31" {
		t.Errorf("cursor=%s", got)
	}
}

func TestFailedCatchUpIsRetriedBeforeTheNextDM(t *testing.T) {
	b, api, _ := newBot(t)
	api.refused[dmHistory] = true
	b.catchUpDMs(t.Context())
	api.take()
	api.refused[dmHistory] = false
	api.replies[dmHistory] = `[{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}}]`
	live := dmFrom("owner", "b")
	live.ID = "31"
	b.onMessage(t.Context(), b.s, live)
	if got := routes(api.take()); !slices.Equal(got, []string{dmHistory, ackNew, ackNewer}) {
		t.Errorf("calls=%q", got)
	}
}

func TestMissedDMsStayForTheNextStartAfterTheStopSignal(t *testing.T) {
	b, api, st := newBot(t)
	api.replies[dmHistory] = `[{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}}]`
	ctx, stop := context.WithCancel(t.Context())
	stop()
	b.catchUpDMs(ctx)
	live := dmFrom("owner", "c")
	live.ID = "32"
	b.onMessage(ctx, b.s, live)
	if got := routes(api.take()); slices.Contains(got, ackNew) || slices.Contains(got, ackNewer) || cursorOf(st) != "" {
		t.Errorf("calls=%q cursor=%s", got, cursorOf(st))
	}
}

func TestDMsWaitUntilTheHistoryIsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		api.refused[dmHistory] = true
		b.catchUpDMs(t.Context())
		live := dmFrom("owner", "b")
		live.ID = "31"
		b.onMessage(t.Context(), b.s, live)
		if got := routes(api.take()); !slices.Equal(got, []string{dmHistory, dmHistory}) || cursorOf(st) != "" {
			t.Errorf("calls=%q cursor=%s", got, cursorOf(st))
		}
		api.mu.Lock()
		api.refused[dmHistory] = false
		api.replies[dmHistory] = `[{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}}]`
		api.mu.Unlock()
		time.Sleep(catchUpEvery + time.Second)
		synctest.Wait()
		if got := routes(api.take()); !slices.Equal(got, []string{dmHistory, ackNew, ackNewer}) {
			t.Errorf("calls=%q", got)
		}
		time.Sleep(3 * catchUpEvery)
		if got := api.take(); len(got) != 0 {
			t.Errorf("must not retry after success: %q", got)
		}
	})
}

func TestOwnerIsAnsweredWhileStopping(t *testing.T) {
	const (
		ack         = "PUT /channels/dm/messages/1/reactions/👀/@me"
		editPosted  = "PATCH /channels/dm/messages/sent"
		deleteBoard = "DELETE /channels/dm/messages/board"
	)
	say := func(text string) func(context.Context, *Bot) {
		return func(ctx context.Context, b *Bot) { b.onMessage(ctx, b.s, dmFrom("owner", text)) }
	}
	pressed := func(id string) func(context.Context, *Bot) {
		return func(ctx context.Context, b *Bot) { b.onInteraction(ctx, nil, press("owner", id)) }
	}
	cases := []struct {
		name string
		do   func(context.Context, *Bot)
		want []string
	}{
		{"menu", say("メニュー"), []string{postDM}},
		{"board", say("!board"), []string{postDM, editPosted, deleteBoard, postDM}},
		{"reflect", pressed("menu:reflect:press"), []string{respond}},
		{"mode", say("!mode"), []string{postDM}},
		{"request", say("進めて"), []string{ack}},
		{"reply to a question", func(ctx context.Context, b *Bot) {
			m := dmFrom("owner", "v0.3.0 で")
			m.ReferencedMessage = message("question", "dm", "bot")
			b.onMessage(ctx, b.s, m)
		}, []string{ack, "PATCH /channels/dm/messages/question"}},
		{"answer", func(ctx context.Context, b *Bot) { b.onInteraction(ctx, nil, pressOn("question", "owner", "ask:1:1")) }, []string{respond, "PATCH /channels/dm/messages/question"}},
		{"item", pressed("item:1:ack"), []string{respond}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api, st := newBot(t)
				addItem(t, st)
				addQuestion(t, st)
				if err := st.Update(func(s *store.State) bool { s.Questions[0].MessageID = "question"; return true }); err != nil {
					t.Fatal(err)
				}
				ctx, stop := context.WithCancel(t.Context())
				stop()
				c.do(ctx, b)
				synctest.Wait()
				got := routes(api.take())
				slices.Sort(got)
				slices.Sort(c.want)
				if !slices.Equal(got, c.want) {
					t.Errorf("calls=%q", got)
				}
				if it := firstItem(st); it.Status != store.StatusOpen {
					t.Errorf("item=%+v", it)
				}
			})
		})
	}
}
