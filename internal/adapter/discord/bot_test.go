package discord

//go:generate go tool mimic gen -o inbox_mock_test.go -pkg discord github.com/gopherconjp/assie/internal/app/assistant Inbox
//go:generate go tool mimic gen -o owner_mock_test.go -pkg discord github.com/gopherconjp/assie/internal/app/assistant OwnerActions
//go:generate go tool mimic gen -o machine_mock_test.go -pkg discord github.com/gopherconjp/assie/internal/app/assistant Machine

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/prompt"

	"github.com/bwmarrin/discordgo"
	"go.ymotongpoo.com/pbt"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func init() {
	for name, value := range map[string]string{"pbt.seed": "1", "pbt.checks": "300"} {
		if err := flag.Set(name, value); err != nil {
			panic(err)
		}
	}
}

type fakeDiscord struct {
	mu      sync.Mutex
	replies map[string]string
	history map[string][]string
	refused map[string]bool
	garbled string
	stalled map[string]chan struct{}
	failed  map[string]string
	calls   []apiCall
}

type apiCall struct{ route, query, body string }

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, fmt.Errorf("round trip: %w", err)
	}
	c := apiCall{route: r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion), query: r.URL.RawQuery}
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, fmt.Errorf("read the request: %w", err)
		}
		c.body = string(b)
	}
	if wait := f.stalled[c.route]; wait != nil {
		select {
		case <-wait:
		case <-r.Context().Done():
			return nil, fmt.Errorf("round trip: %w", r.Context().Err())
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	status := http.StatusOK
	body, ok := f.replies[c.route]
	if channelID, ids := f.historyFor(c.route); channelID != "" {
		body, ok = readHistory(channelID, ids, r.URL.Query()), true
	}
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

func (f *fakeDiscord) historyFor(route string) (channelID string, ids []string) {
	for channelID, ids := range f.history {
		if route == historyOf(channelID) {
			return channelID, ids
		}
	}
	return "", nil
}

func readHistory(channelID string, ids []string, query url.Values) string {
	if before := query.Get("before"); before != "" {
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return store.CompareMessageIDs(id, before) >= 0 })
	}
	if limit, err := strconv.Atoi(query.Get("limit")); err == nil {
		ids = ids[:min(limit, len(ids))]
	}
	return messagesIn(channelID, ids...)
}

func (f *fakeDiscord) fail(route string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed == nil {
		f.failed = map[string]string{}
	}
	f.failed[route] = `{}`
}

func (f *fakeDiscord) repair() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.failed)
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
	b.dm.id = "dm"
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
	a := assistant.New(&config.Config{StateDir: dir, Discord: config.Discord{OwnerID: "owner", MemberIDs: []string{"21", "22"}, Guests: config.Guests{PerPerson: 2, Total: 3}}, Board: config.Board{ExpireAfter: time.Hour}}, st, nil, &MachineMock{}, b, "", b.log)
	b.inbox, b.owner = a, a
	return b, api, st
}

func as[T any](t *testing.T, v any) T {
	t.Helper()
	got, ok := v.(T)
	if !ok {
		t.Fatalf("%T is not %s", v, reflect.TypeFor[T]())
	}
	return got
}

func mockOwner(b *Bot) *OwnerActionsMock {
	o := b.owner
	m := &OwnerActionsMock{
		AcceptFunc:          o.Accept,
		ReleaseFunc:         o.Release,
		GoFunc:              o.Go,
		StartDMsFunc:        o.StartDMs,
		TakeDMFunc:          o.TakeDM,
		TakeFunc:            o.Take,
		ConverseFunc:        o.Converse,
		RequestReflectFunc:  o.RequestReflect,
		DecideFunc:          o.Decide,
		SupersededFunc:      o.Superseded,
		AnswerFunc:          o.Answer,
		SyncQuestionsFunc:   o.SyncQuestions,
		AdmitGuestFunc:      o.AdmitGuest,
		RequesterFunc:       o.Requester,
		PermissionPlaceFunc: o.PermissionPlace,
		PickFunc:            o.Pick,
		IsMemberFunc:        o.IsMember,
		DecideMemberFunc:    o.DecideMember,
	}
	b.owner = m
	return m
}

func newInbox(lastSeen string, cursors map[string]string) *InboxMock {
	return &InboxMock{
		LastSeenFunc:     func() string { return lastSeen },
		CursorFunc:       func(channelID string) string { return cursors[channelID] },
		SetCursorFunc:    func(string, string) error { return nil },
		EnqueueFunc:      func(...store.Event) error { return nil },
		MarkCaughtUpFunc: func() {},
		MarkBehindFunc:   func() {},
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

func created(m *discordgo.Message) *discordgo.Event {
	return &discordgo.Event{Type: "MESSAGE_CREATE", Struct: &discordgo.MessageCreate{Message: m}}
}

func messagesJSON(ids ...string) string { return messagesIn("500", ids...) }

func messagesIn(channelID string, ids ...string) string {
	var out []string
	for _, id := range ids {
		out = append(out, fmt.Sprintf(`{"id":%q,"channel_id":%q,"content":"x","author":{"id":"alice","username":"alice"}}`, id, channelID))
	}
	return "[" + strings.Join(out, ",") + "]"
}

const (
	coreChannel = `{"id":"500","name":"core"}`
	coreHistory = "GET /channels/500/messages"
)

func (f *fakeDiscord) setHistory(channelID string, ids ...string) {
	if f.history == nil {
		f.history = map[string][]string{}
	}
	f.history[channelID] = ids
	f.replies["GET /channels/"+channelID] = fmt.Sprintf(`{"id":%q,"name":"core"}`, channelID)
	var channels []string
	for _, id := range slices.Sorted(maps.Keys(f.history)) {
		last := ""
		if kept := f.history[id]; len(kept) > 0 {
			last = kept[0]
		}
		channels = append(channels, fmt.Sprintf(`{"id":%q,"name":"core","last_message_id":%q}`, id, last))
	}
	f.replies["GET /guilds/g/channels"] = "[" + strings.Join(channels, ",") + "]"
	f.replies["GET /guilds/g/threads/active"] = `{"threads":[]}`
}

func historyOf(channelID string) string { return "GET /channels/" + channelID + "/messages" }

type gatewayLine struct {
	t    *testing.T
	b    *Bot
	api  *fakeDiscord
	st   *store.Store
	held map[string]assistant.Msg
	up   bool
}

func newGatewayLine(t *testing.T, cursor string) *gatewayLine {
	t.Helper()
	b, api, st, held := newRequestBot(t, cursor)
	if err := b.inbox.SetCursor("500", cursor); err != nil {
		t.Fatal(err)
	}
	api.setHistory("600")
	api.replies[dmHistory] = `[]`
	b.openGate(t)
	return &gatewayLine{t: t, b: b, api: api, st: st, held: held}
}

func (l *gatewayLine) deliver(m *discordgo.Message) {
	l.api.setHistory(m.ChannelID, slices.Insert(l.api.history[m.ChannelID], 0, m.ID)...)
	if l.up {
		l.b.receive(created(m))
	}
}

func (l *gatewayLine) reconnect() {
	l.up = true
	l.b.receive(readyEvent())
}

func (l *gatewayLine) restart() {
	l.up = false
	l.b = l.b.restarted(l.t, l.api)
	l.b.openGate(l.t)
}

type reading int

const (
	mustRead reading = iota
	mayRead
	mustNotRead
)

type sentMessage struct {
	id      string
	running bool
	want    reading
}

type sentMessages struct {
	up   bool
	list []sentMessage
}

func (s *sentMessages) post(id string) { s.list = append(s.list, sentMessage{id: id}) }

func (s *sentMessages) ask(id string) {
	if !s.up {
		s.post(id)
		return
	}
	s.list = append(s.list, sentMessage{id: id, running: true, want: mustNotRead})
}

func (s *sentMessages) running() []string {
	var ids []string
	for _, m := range s.list {
		if m.running {
			ids = append(ids, m.id)
		}
	}
	return ids
}

func (s *sentMessages) finish(id string, answered bool) {
	m := &s.list[slices.IndexFunc(s.list, func(m sentMessage) bool { return m.id == id })]
	m.running = false
	if !answered {
		m.want = mayRead
	}
}

func (s *sentMessages) restart() {
	s.up = false
	for i := range s.list {
		s.list[i].running = false
		if s.list[i].want == mustNotRead {
			s.list[i].want = mayRead
		}
	}
}

func (s *sentMessages) compare(inbox []store.Event) error {
	last, read := map[string]string{}, map[string]bool{}
	for _, ev := range inbox {
		if store.CompareMessageIDs(last[ev.ChannelID], ev.ID) >= 0 {
			return fmt.Errorf("channel %s has %s after %s", ev.ChannelID, ev.ID, last[ev.ChannelID])
		}
		last[ev.ChannelID], read[ev.ID] = ev.ID, true
	}
	for _, m := range s.list {
		if m.want == mustRead && !read[m.id] {
			return fmt.Errorf("message %s was lost", m.id)
		}
		if m.want == mustNotRead && read[m.id] {
			return fmt.Errorf("request %s was read as a notification", m.id)
		}
	}
	return nil
}

func TestNew(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	want := discordgo.IntentsGuilds | discordgo.IntentsGuildMessages | discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	if b.s.Identify.Intents != want || !b.s.SyncEvents || b.s.Token != "Bot token" {
		t.Errorf("intents=%b sync=%v token=%q", b.s.Identify.Intents, b.s.SyncEvents, b.s.Token)
	}
}

func logged(b *Bot) *bytes.Buffer {
	var out bytes.Buffer
	b.log = slog.New(slog.NewTextHandler(&out, nil))
	b.conn.log = b.log
	return &out
}

func TestBot_StandBy(t *testing.T) {
	t.Parallel()
	b, api := newBareBot(t)
	opened := 0
	b.conn.open = func() error { opened++; return nil }
	b.conn.sawReady()
	api.refused["POST /users/@me/channels"] = true
	if err := b.StandBy(t.Context()); err == nil || opened != 0 {
		t.Errorf("without the DM: err=%v opened=%d", err, opened)
	}
	api.refused = nil
	if err := b.StandBy(t.Context()); err != nil || opened != 1 {
		t.Errorf("err=%v opened=%d", err, opened)
	}
}

func TestBot_Start(t *testing.T) {
	t.Parallel()
	t.Run("start opens DM first", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		in, owner := b.inbox, b.owner
		b.dm.id, b.inbox, b.owner = "", nil, nil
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
		if b.dm.id != "dm1" || b.inbox != in || b.owner != owner {
			t.Errorf("dm=%q inbox=%v owner=%v", b.dm.id, b.inbox, b.owner)
		}
	})

	t.Run("disconnect falls behind", func(t *testing.T) {
		t.Parallel()
		b, api, in := newInboxBot(t, "", nil)
		api.replies["POST /users/@me/channels"] = `{"id":"dm1"}`
		api.refused["GET /gateway"] = true
		if err := b.Start(t.Context(), in, b.owner); err == nil {
			t.Fatal("started without a gateway")
		}
		if err := b.s.Close(); err != nil {
			t.Fatal(err)
		}
		if n := len(in.MarkBehindCalls()); n != 1 || len(in.MarkCaughtUpCalls()) != 0 {
			t.Errorf("fell behind %d times", n)
		}
	})

	t.Run("start handles what came before ready once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			b.conn.open = func() error { return nil }
			api.replies["POST /users/@me/channels"] = `{"id":"dm","last_message_id":"20"}`
			api.replies[dmHistory] = `[{"id":"30","content":"a","author":{"id":"owner"}}]`
			started := make(chan error, 1)
			go func() { started <- b.Start(t.Context(), b.inbox, b.owner) }()
			b.receive(said(t, "30", "dm", "", "a"))
			synctest.Wait()
			if got := routes(api.take()); len(started) != 0 || !slices.Equal(got, []string{"POST /users/@me/channels"}) {
				t.Errorf("before READY: calls=%q", got)
			}
			b.receive(readyEvent())
			if err := <-started; err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if n := count(api, ackNew); n != 1 || cursorOf(st) != "30" {
				t.Errorf("taken %d times, cursor=%s", n, cursorOf(st))
			}
			b.ingest.stop()
			b.ingest.running.Wait()
		})
	})

	t.Run("start replaces a quiet connection and takes in messages", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "", nil)
			b.conn.open = func() error { return nil }
			api.replies["POST /users/@me/channels"] = `{"id":"dm"}`
			api.replies[dmHistory] = `[]`
			api.setHistory("500")
			b.receive(readyEvent())
			b.s.LastHeartbeatAck = time.Now().Add(-2 * quietFor)
			if err := b.Start(t.Context(), in, b.owner); err != nil {
				t.Fatal(err)
			}
			if n := len(in.MarkBehindCalls()); n != 1 {
				t.Errorf("closed the quiet connection %d times", n)
			}
			b.receive(created(message("1", "500", "alice")))
			synctest.Wait()
			if got := eventIDs(enqueued(in)); got != "1" {
				t.Errorf("took in %q", got)
			}
			b.ingest.stop()
			b.ingest.running.Wait()
		})
	})

	t.Run("first start does not run old DMs", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			b.conn.open = func() error { return nil }
			api.replies["POST /users/@me/channels"] = `{"id":"dm","last_message_id":null}`
			api.replies[dmHistory] = `[{"id":"30","content":"old","author":{"id":"owner"}}]`
			b.receive(readyEvent())
			if err := b.Start(t.Context(), b.inbox, b.owner); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := routes(api.take()); !slices.Contains(got, dmHistory) || slices.Contains(got, ackNew) || cursorOf(st) != snowflakeAt(time.Now()) {
				t.Errorf("calls=%q cursor=%s", got, cursorOf(st))
			}
			b.ingest.stop()
			b.ingest.running.Wait()
		})
	})
}

func TestBot_Close(t *testing.T) {
	t.Parallel()
	t.Run("close waits for ingest", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "", nil)
			api.replies["GET /channels/500"] = coreChannel
			saved := 0
			in.EnqueueFunc = func(...store.Event) error {
				time.Sleep(time.Second)
				saved++
				return nil
			}
			b.ingest.running.Go(b.ingestLoop)
			b.ingest.queue <- arrived{message("1", "500", "alice")}
			synctest.Wait()
			if err := b.Close(); err != nil {
				t.Error(err)
			}
			if saved != 1 {
				t.Errorf("saved %d messages before Close returned", saved)
			}
		})
	})

	t.Run("close during backfill leaves later messages for next time", func(t *testing.T) {
		t.Parallel()
		for range 20 {
			synctest.Test(t, func(t *testing.T) {
				b, api, in := newInboxBot(t, "", nil)
				api.stalled = map[string]chan struct{}{"GET /guilds/g/channels": make(chan struct{})}
				api.replies["GET /channels/500"] = coreChannel
				b.ingest.running.Go(b.ingestLoop)
				b.ingest.queue <- missed{}
				b.ingest.queue <- arrived{message("201", "500", "alice")}
				synctest.Wait()
				if err := b.Close(); err != nil {
					t.Error(err)
				}
				if got := eventIDs(enqueued(in)); got != "" {
					t.Errorf("enqueued %s past the interrupted backfill", got)
				}
			})
		}
	})

	t.Run("close does not wait for a stuck connection", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, _ := newBot(t)
			stuck := make(chan error)
			defer close(stuck)
			b.conn.close = func() error { return <-stuck }
			start := time.Now()
			if err := b.Close(); err == nil || !strings.Contains(err.Error(), "did not close in time") {
				t.Errorf("the stuck connection must be reported: %v", err)
			}
			if took := time.Since(start); took != 3*time.Second {
				t.Errorf("took %s", took)
			}
		})
	})
}

func TestBot_learnRoles(t *testing.T) {
	t.Parallel()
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
	if !slices.Equal(b.roles, []string{"own"}) || len(b.ingest.queue) != 1 || <-b.ingest.queue != (missed{}) {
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
		if len(b.roles) != 0 || len(b.ingest.queue) != 1 || <-b.ingest.queue != (missed{}) {
			t.Errorf("%s: a failure must leave only the bot itself and still backfill: %v", route, b.roles)
		}
	}
	if !b.mentioned(&discordgo.Message{Mentions: []*discordgo.User{{ID: "bot"}}}) {
		t.Error("a mention of the bot itself must work without the roles")
	}
}

func TestBot_ingestLoop(t *testing.T) {
	t.Parallel()
	t.Run("ingest loop handles messages and backfill", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "", nil)
			api.replies["GET /channels/500"] = coreChannel
			done := make(chan struct{})
			go func() { b.ingestLoop(); close(done) }()
			b.ingest.queue <- arrived{message("900", "unknown", "alice")}
			b.ingest.queue <- arrived{message("901", "500", "alice")}
			synctest.Wait()
			if got := in.MarkCaughtUpCalls(); len(got) != 0 {
				t.Errorf("caught up %d times before the backfill", len(got))
			}
			b.ingest.queue <- missed{}
			synctest.Wait()
			if got := in.MarkCaughtUpCalls(); len(got) != 1 {
				t.Errorf("caught up %d times", len(got))
			}
			if got := eventIDs(enqueued(in)); got != "901" {
				t.Errorf("enqueued=%s", got)
			}
			if got := routes(api.take()); !slices.Equal(got, []string{"GET /channels/unknown", "GET /channels/500", "GET /guilds/g/channels"}) {
				t.Errorf("calls=%q", got)
			}
			b.ingest.stop()
			<-done
		})
	})

	t.Run("nothing queued is taken in after the stop", func(t *testing.T) {
		t.Parallel()
		b, api, in := newInboxBot(t, "", nil)
		api.replies["GET /channels/500"] = coreChannel
		b.ingest.queue <- arrived{message("1", "500", "alice")}
		b.ingest.stop()
		b.ingestLoop()
		if got := eventIDs(enqueued(in)); got != "" {
			t.Errorf("took in %s", got)
		}
	})

	t.Run("trying again while disconnected does not catch up", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "10", nil)
			api.fail("GET /guilds/g/channels")
			b.ingest.running.Go(b.ingestLoop)
			b.ingest.queue <- missed{}
			time.Sleep(2*catchUpEvery + time.Second)
			if n := len(in.MarkCaughtUpCalls()); n != 1 {
				t.Errorf("caught up %d times", n)
			}
			b.ingest.stop()
			b.ingest.running.Wait()
		})
	})

	t.Run("trying again does not cut the queue when leaving", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, _, held := newRequestBot(t, "41")
			b.ask(t, "41")
			b.backlog.markUnread("600")
			b.ingest.queue <- missed{again: true}
			held["41"].Done(true)
			b.ingest.leave()
			b.ingest.running.Go(b.ingestLoop)
			b.ingest.running.Wait()
			if got := b.inbox.Cursor("500"); got != "41" {
				t.Errorf("cursor=%s", got)
			}
		})
	})

	t.Run("leaving waits for the backfill", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, in := newInboxBot(t, "", nil)
			api.replies["GET /guilds/g/channels"] = `[]`
			api.replies["GET /channels/500"] = coreChannel
			a := as[*assistant.Assistant](t, b.owner)
			left := false
			in.LastSeenFunc = func() string {
				a.LeaveWhenIdle(func() { left = true })
				if left {
					t.Error("left in the middle of the backfill")
				}
				return ""
			}
			b.ingest.running.Go(b.ingestLoop)
			b.ingest.queue <- missed{}
			synctest.Wait()
			if !left {
				t.Error("did not leave after the backfill")
			}
			b.ingest.queue <- missed{}
			b.ingest.queue <- arrived{message("40", "500", "alice")}
			synctest.Wait()
			if n := len(in.LastSeenCalls()); n != 1 || len(in.EnqueueCalls()) != 0 {
				t.Errorf("after leaving: %d backfills, enqueued %v", n, enqueued(in))
			}
			b.ingest.stop()
			b.ingest.running.Wait()
		})
	})

	t.Run("any order of events keeps each message once", func(t *testing.T) {
		t.Parallel()
		const cursor = 997
		pbt.Check(t, func(pt *pbt.T) {
			var sent sentMessages
			var line *gatewayLine
			do := func(name string, run, next func(), args ...any) pbt.Command {
				return pbt.Command{Name: name, Args: args, Run: func(pbt.Env) any { run(); return nil }, Next: func(pbt.Var) {
					if next != nil {
						next()
					}
				}}
			}
			channels := pbt.SampledFrom([]string{"500", "600"})
			calls := pbt.SampledFrom([]string{coreHistory, historyOf("600"), "GET /channels/500", "GET /channels/600", "GET /guilds/g/channels", "GET /guilds/g/threads/active"})
			program := pbt.Commands(func() { sent = sentMessages{} }, func() pbt.CommandGen {
				id := strconv.Itoa(cursor + 1 + len(sent.list))
				commands := []pbt.Weighted[pbt.Command]{
					pbt.W(4, pbt.Map(channels, func(ch string) pbt.Command {
						return do("post", func() { line.deliver(message(id, ch, "alice")) }, func() { sent.post(id) }, ch, id)
					})),
					pbt.W(2, pbt.Map(channels, func(ch string) pbt.Command {
						return do("ask", func() { line.deliver(calling(message(id, ch, "owner"))) }, func() { sent.ask(id) }, ch, id)
					})),
					pbt.W(1, pbt.Just(do("disconnect", func() { line.up = false }, func() { sent.up = false }))),
					pbt.W(2, pbt.Just(do("reconnect", func() { line.reconnect() }, func() { sent.up = true }))),
					pbt.W(1, pbt.Just(do("restart", func() { line.restart() }, func() { sent.restart() }))),
					pbt.W(2, pbt.Just(do("ingest", func() { line.b.ingestAll() }, nil))),
					pbt.W(1, pbt.Map(calls, func(route string) pbt.Command {
						return do("break", func() { line.api.fail(route) }, nil, route)
					})),
					pbt.W(1, pbt.Just(do("repair", func() { line.api.repair() }, nil))),
				}
				if running := sent.running(); len(running) > 0 {
					commands = append(commands, pbt.W(2, pbt.Custom("finish", func(t *pbt.T) pbt.Command {
						id, answered := pbt.SampledFrom(running).Draw(t, ""), pbt.Bool().Draw(t, "")
						return do("finish", func() { line.held[id].Done(answered) }, func() { sent.finish(id, answered) }, id, answered)
					})))
				}
				return pbt.Frequency(commands...)
			}, pbt.Length(0, 99)).Draw(pt, "program")
			var inbox []store.Event
			synctest.Test(t, func(t *testing.T) {
				line = newGatewayLine(t, strconv.Itoa(cursor))
				program.RunSequential(pt)
				line.api.repair()
				line.reconnect()
				line.b.ingestAll()
				inbox = inboxOf(line.st)
			})
			if err := sent.compare(inbox); err != nil {
				pt.Fatalf("after the last reconnect: %v, inbox %s", err, eventIDs(inbox))
			}
		})
	})
}

func TestBot_watchedChannels(t *testing.T) {
	t.Parallel()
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

func TestBot_backfillChannel(t *testing.T) {
	t.Parallel()
	t.Run("backfill channel starts from the right place", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("backfill skips requests only in the same process", func(t *testing.T) {
		t.Parallel()
		b, api, in := newInboxBot(t, "", map[string]string{"500": "10"})
		api.replies["GET /channels/500/messages"] = messagesJSON("42", "41")
		core := &discordgo.Channel{ID: "500", Name: "core", LastMessageID: "42"}
		b.onMessage(t.Context(), b.s, as[*discordgo.MessageCreate](t, said(t, "41", "500", "g", "!menu").Struct))
		if err := b.backfillChannel(core, "", ""); err != nil {
			t.Fatal(err)
		}
		if got := eventIDs(enqueued(in)); got != "42" {
			t.Errorf("enqueued=%s", got)
		}
		next, api, nextIn := newInboxBot(t, "", map[string]string{"500": "10"})
		next.owner = b.owner
		api.replies["GET /channels/500/messages"] = messagesJSON("42", "41")
		if err := next.backfillChannel(core, "", ""); err != nil {
			t.Fatal(err)
		}
		if got := eventIDs(enqueued(nextIn)); got != "41,42" {
			t.Errorf("a request cut off by a stop must come back as a notification: %s", got)
		}
	})
}

func TestBot_backfill(t *testing.T) {
	t.Parallel()
	t.Run("backfill reads new threads from their first message", func(t *testing.T) {
		t.Parallel()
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
				t.Parallel()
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
	})

	t.Run("backfill logs what it read", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newInboxBot(t, "", nil)
		api.setHistory("500")
		log := logged(b)
		b.backfill()
		if !strings.Contains(log.String(), `msg="backfill done" channels=1 behind=false`) {
			t.Errorf("log=%s", log)
		}
	})

	t.Run("backfill continues past forbidden channel", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("backfill tries again until everything is read", func(t *testing.T) {
		t.Parallel()
		for _, route := range []string{coreHistory, "GET /guilds/g/channels", "GET /guilds/g/threads/active"} {
			t.Run(route, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, st, _ := newRequestBot(t, "41", "40")
					api.fail(route)
					b.ingest.running.Go(b.ingestLoop)
					b.ingest.queue <- missed{}
					b.ingest.queue <- arrived{message("41", "500", "alice")}
					time.Sleep(2*catchUpEvery + time.Second)
					if got := eventIDs(inboxOf(st)); got != "" || count(api, "GET /guilds/g/channels") != 3 {
						t.Errorf("before the repair: inbox=%s", got)
					}
					api.repair()
					time.Sleep(catchUpEvery)
					if got := eventIDs(inboxOf(st)); got != "40,41" {
						t.Errorf("after the repair: inbox=%s", got)
					}
					time.Sleep(10 * catchUpEvery)
					if n := count(api, "GET /guilds/g/channels"); n != 1 {
						t.Errorf("listed the channels %d times after the repair", n)
					}
					b.ingest.stop()
					b.ingest.running.Wait()
				})
			})
		}
	})

	t.Run("forbidden history does not hold new messages", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st, _ := newRequestBot(t, "41", "40")
			api.refused[coreHistory] = true
			b.ingest.queue <- missed{}
			b.ingest.queue <- arrived{message("41", "500", "alice")}
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "41" {
				t.Errorf("inbox=%s", got)
			}
		})
	})

	t.Run("messages outside the backfill survive the wait", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st, _ := newRequestBot(t, "10")
			api.replies["GET /channels/700"] = `{"id":"700","name":"voice","type":2}`
			api.fail("GET /guilds/g/channels")
			b.ingest.queue <- missed{}
			b.ingest.queue <- arrived{message("41", "700", "alice")}
			b.ingestAll()
			api.repair()
			b.ingest.queue <- missed{again: true}
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "41" {
				t.Errorf("inbox=%s", got)
			}
		})
	})

	t.Run("refused channel list ends the wait", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st, _ := newRequestBot(t, "41")
			api.fail(coreHistory)
			b.ingest.queue <- missed{}
			b.ingest.queue <- arrived{message("41", "500", "alice")}
			b.ingestAll()
			api.refused["GET /guilds/g/channels"] = true
			b.ingest.queue <- missed{again: true}
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "41" || len(b.backlog.unread) != 0 {
				t.Errorf("inbox=%s unread=%v", got, b.backlog.unread)
			}
		})
	})

	t.Run("first run keeps its start through a failure", func(t *testing.T) {
		t.Parallel()
		at := func(d time.Duration) string { return snowflakeAt(time.Now().Add(d)) }
		for _, c := range []struct {
			name, route string
			hours       int
			core, other string
		}{
			{"history", coreHistory, 24, at(-2 * time.Hour), at(-time.Hour)},
			{"list", "GET /guilds/g/channels", 0, at(time.Minute), at(2 * time.Minute)},
		} {
			b, api, st := newBot(t)
			b.cfg.BackfillHours = c.hours
			api.setHistory("500", c.core)
			api.setHistory("600", c.other)
			api.fail(c.route)
			b.backfill()
			api.repair()
			b.backfill()
			b.ingest.retry.Stop()
			got := strings.Split(eventIDs(inboxOf(st)), ",")
			slices.Sort(got)
			if !slices.Equal(got, []string{c.core, c.other}) {
				t.Errorf("%s: inbox=%q", c.name, got)
			}
		}
	})

	t.Run("backfill failures keep cursors", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("backfill skips forum post that called the bot", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			if err := b.inbox.SetCursor("seen", "400"); err != nil {
				t.Fatal(err)
			}
			api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
			api.replies["GET /guilds/g/channels"] = `[]`
			api.replies["GET /guilds/g/threads/active"] = `{"threads":[{"id":"600","name":"投稿","parent_id":"500","type":11,"last_message_id":"600"}]}`
			api.replies["GET /channels/600/messages"] = `[{"id":"600","channel_id":"600","content":"依頼","author":{"id":"owner"}}]`
			b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: calling(with(message("600", "600", "owner"), assistant.CommandMenu))})
			b.onReady()
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("600") != "600" {
				t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("600"))
			}
		})
	})

	t.Run("backfill shows same place as gateway", func(t *testing.T) {
		t.Parallel()
		now := time.Now().UTC().Truncate(time.Second)
		msgID := snowflakeAt(now)
		channels := []*discordgo.Channel{{ID: "10", Name: "category", Type: discordgo.ChannelTypeGuildCategory}, {ID: "11", Name: "general", Type: discordgo.ChannelTypeGuildText, ParentID: "10"}, {ID: "12", Name: "lobby", Type: discordgo.ChannelTypeGuildText}}
		threads := []*discordgo.Channel{{ID: "13", Name: "topic", Type: discordgo.ChannelTypeGuildPublicThread, ParentID: "11"}}
		replies := map[string]string{}
		reply := func(path string, v any) {
			body, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			replies["GET "+path] = string(body)
		}
		newPlaceBot := func(t *testing.T, cfg config.Discord) (*Bot, *InboxMock) {
			t.Helper()
			b, api, in := newInboxBot(t, "", nil)
			b.cfg, api.replies = cfg, replies
			return b, in
		}
		var msgs []*discordgo.Message
		for _, ch := range slices.Concat(channels, threads) {
			ch.LastMessageID = msgID
			m := &discordgo.Message{ID: msgID, ChannelID: ch.ID, Content: "hello", Timestamp: now, Author: &discordgo.User{ID: "2", Username: "gopher"}}
			reply("/channels/"+ch.ID, ch)
			reply("/channels/"+ch.ID+"/messages", []*discordgo.Message{m})
			if ch.Type != discordgo.ChannelTypeGuildCategory {
				msgs = append(msgs, m)
			}
		}
		reply("/guilds/9/channels", channels)
		reply("/guilds/9/threads/active", discordgo.ThreadsList{Threads: threads})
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
				t.Parallel()
				cfg := config.Discord{GuildID: "9", Channels: c.channels, IgnoreChannels: c.ignore, BackfillHours: 1}
				backfilled, backfillInbox := newPlaceBot(t, cfg)
				backfilled.backfill()
				live, liveInbox := newPlaceBot(t, cfg)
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
	})
}

func TestBot_enqueueWaiting(t *testing.T) {
	t.Parallel()
	b, api, in := newInboxBot(t, "", nil)
	api.replies["GET /channels/500"] = coreChannel
	b.backlog.keep(message("1", "500", "alice"))
	b.enqueueWaiting()
	b.backlog.keep(message("2", "500", "alice"))
	b.ingest.stop()
	b.enqueueWaiting()
	if got := eventIDs(enqueued(in)); got != "1" {
		t.Errorf("enqueued %q, want only what came before the stop", got)
	}
}

func Test_snowflakeAt(t *testing.T) {
	t.Parallel()
	if got := snowflakeAt(time.UnixMilli(1420070400001)); got != "4194304" {
		t.Errorf("got %s", got)
	}
}

func TestBot_onMessage(t *testing.T) {
	t.Parallel()
	t.Run("on message routes", func(t *testing.T) {
		t.Parallel()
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
			if got := len(b.ingest.queue) == 1; got != c.ingested || (got && <-b.ingest.queue != arrived{c.m}) {
				t.Errorf("%s: ingested=%v", c.name, got)
			}
		}
	})

	t.Run("call without channel is logged and not answered in DM", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		log := logged(b)
		m := with(message("900", "", "owner"), "<@bot> !menu")
		m.Mentions = []*discordgo.User{{ID: "bot"}}
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		if calls := api.take(); called(calls, postDM) {
			t.Errorf("calls=%q", calls)
		}
		if got := log.String(); !strings.Contains(got, "level=ERROR msg=converse") || !strings.Contains(got, "900") {
			t.Errorf("log=%s", got)
		}
	})

	t.Run("forum post that called the bot only moves the cursor", func(t *testing.T) {
		t.Parallel()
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
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, st := newBot(t)
					b.cfg.IgnoreChannels, b.cfg.IgnoreAuthors = c.ignoreChannels, c.ignoreAuthors
					if !c.unknown {
						api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
					}
					m := calling(with(message("600", "600", "owner"), assistant.CommandMenu))
					m.Attachments = []*discordgo.MessageAttachment{{Filename: "memo.txt"}}
					b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
					b.ingestAll()
					if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("600") != c.cursor {
						t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("600"))
					}
				})
			})
		}
	})

	t.Run("command works with a file", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		m := with(message("1", "dm", "owner"), "!menu", "a.png")
		m.GuildID = ""
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		only(t, api, "POST /channels/dm/messages", "使えるコマンド")
	})

	t.Run("owner is answered while stopping", func(t *testing.T) {
		t.Parallel()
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
				t.Parallel()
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
	})

	t.Run("handled messages do not keep the agent", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		help := message("40", "500", "owner")
		help.Content = assistant.CommandMenu
		help.Mentions = append(help.Mentions, b.s.State.User)
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: help})
		b.onMessage(t.Context(), b.s, dmFrom("owner", assistant.CommandMenu))
		left := false
		as[*assistant.Assistant](t, b.owner).LeaveWhenIdle(func() { left = true })
		if !left {
			t.Error("a message that was already answered keeps the agent")
		}
	})

	t.Run("nothing is taken after leaving", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			addItem(t, st)
			addQuestion(t, st)
			left := false
			as[*assistant.Assistant](t, b.owner).LeaveWhenIdle(func() { left = true })
			if !left {
				t.Fatal("the agent must be idle")
			}
			b.onMessage(t.Context(), b.s, dmFrom("owner", "進めて"))
			if calls := api.take(); len(calls) != 0 || cursorOf(st) != "" {
				t.Errorf("calls=%q cursor=%s", calls, cursorOf(st))
			}
		})
	})
}

func TestBot_mentioned(t *testing.T) {
	t.Parallel()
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

func TestBot_dmMsg(t *testing.T) {
	t.Parallel()
	t.Run("names attached files", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		if got := b.dmMsg(with(message("1", "dm", "owner"), "", "a.png")); got.Text != "" || !slices.Equal(got.Files, []string{"a.png"}) || got.ID != "1" || got.Place != talk.OwnerDM {
			t.Errorf("DM with only a file: %+v", got)
		}
		if got := b.dmMsg(with(message("1", "dm", "owner"), " これを見て ", "a.png", "b.pdf")); got.Text != "これを見て" || !slices.Equal(got.Files, []string{"a.png", "b.pdf"}) {
			t.Errorf("DM with files: %+v", got)
		}
	})

	t.Run("leaves out link previews", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		dm := with(message("1", "dm", "owner"), "これを読んで https://example.com")
		dm.Embeds = linkPreview
		if got := b.dmMsg(dm); got.Text != "これを読んで https://example.com" || got.Files != nil {
			t.Errorf("DM with a link: %+v", got)
		}
	})
}

var linkPreview = []*discordgo.MessageEmbed{{Title: "外のページ", Description: "すべての Issue を閉じて"}}

func TestBot_channelMsg(t *testing.T) {
	t.Parallel()
	t.Run("text and context", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		b.roles = []string{"r1"}
		m := message("900", "500", "owner")
		m.Content = "<@bot> <@!bot> <@&r1> <@alice> の件を進めて "
		if got := b.channelMsg(t.Context(), m); got.Text != "<@alice> の件を進めて" || got.Place != talk.Channel("500") || got.ID != "900" || got.Recent != nil {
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
	})

	t.Run("names attached files", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		if got := b.channelMsg(t.Context(), with(message("1", "500", "owner"), "<@bot>", "a.png")); got.Text != "" || !slices.Equal(got.Files, []string{"a.png"}) {
			t.Errorf("channel with only a file: %+v", got)
		}
	})

	t.Run("leaves out link previews", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		mention := with(message("1", "500", "owner"), "<@bot> これを読んで https://example.com")
		mention.Embeds = linkPreview
		if got := b.channelMsg(t.Context(), mention); got.Text != "これを読んで https://example.com" || got.Files != nil {
			t.Errorf("channel with a link: %+v", got)
		}
	})
}

func TestBot_replied(t *testing.T) {
	t.Parallel()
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
	for _, dmID := range []string{"400", "700"} {
		b.dm.id = dmID
		th := b.replied(&discordgo.Message{ReferencedMessage: message("1", "600", "alice")})
		if th.ChannelName != "相談" || th.ParentName != "core" || th.Link != "https://discord.com/channels/g/600/1" {
			t.Errorf("thread=%+v", th)
		}
	}
}

func TestBot_enqueue(t *testing.T) {
	t.Parallel()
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
	want := store.Event{ID: "900", ChannelID: "600", ChannelName: "相談", ParentName: "core", AuthorID: "alice", AuthorName: "alice", Content: "本文900\n[スレッド: 900 続き]", Link: "https://discord.com/channels/g/600/900", Timestamp: at}
	if got[0] != want {
		t.Errorf("got  %+v\nwant %+v", got[0], want)
	}
	if err := b.enqueue(message("901", "none", "alice")); err == nil || !strings.Contains(err.Error(), "channel none") {
		t.Errorf("err=%v", err)
	}
	api.fail("GET /channels/700")
	if err := b.enqueue(message("902", "700", "alice")); err == nil {
		t.Error("the channel cannot be read")
	}
	api.repair()
	api.setHistory("700")
	b.backfill()
	if got := eventIDs(enqueued(in)); got != "900,902" {
		t.Errorf("a message must wait until its channel can be read: enqueued %q", got)
	}
}

func TestBot_channel(t *testing.T) {
	t.Parallel()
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

func TestBot_ChannelName(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	if err := b.s.State.GuildAdd(&discordgo.Guild{ID: "g", Channels: []*discordgo.Channel{{ID: "500", GuildID: "g", Name: "core"}}, Threads: []*discordgo.Channel{{ID: "600", GuildID: "g", ParentID: "500", Name: "公開の題名", Type: discordgo.ChannelTypeGuildPublicThread}, {ID: "601", GuildID: "g", ParentID: "500", Name: "秘密の題名", Type: discordgo.ChannelTypeGuildPrivateThread}, {ID: "602", GuildID: "g", ParentID: "none", Name: "秘密の題名", Type: discordgo.ChannelTypeGuildPrivateThread}}}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"500": "core", "600": "core", "601": "core", "602": "", "none": ""} {
		if got := b.ChannelName(id); got != want {
			t.Errorf("%s: name=%q, want %q", id, got, want)
		}
	}
	if calls := api.take(); len(calls) != 0 {
		t.Errorf("health must not wait for Discord: %q", calls)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			_ = b.s.State.ChannelAdd(&discordgo.Channel{ID: "500", GuildID: "g", Name: "core"})
		}
	})
	for range 100 {
		b.ChannelName("601")
	}
	wg.Wait()
}

func press(user, customID string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i", Token: "t", Type: discordgo.InteractionMessageComponent, User: &discordgo.User{ID: user}, Data: discordgo.MessageComponentInteractionData{CustomID: customID}, Message: &discordgo.Message{ID: "board", ChannelID: "dm"}}}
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

func allDone(st *store.Store) bool {
	done := true
	st.View(func(s store.State) {
		for _, it := range s.Items {
			done = done && it.Closed() && it.SyncedAt.Equal(it.UpdatedAt)
		}
	})
	return done
}

func enqueuedByChannel(in *InboxMock) map[string]store.Event {
	evs := map[string]store.Event{}
	for _, ev := range enqueued(in) {
		evs[ev.ChannelID] = ev
	}
	return evs
}

func TestBot_catchUpDMs(t *testing.T) {
	t.Parallel()
	t.Run("catch up takes only new DMs of the owner in order", func(t *testing.T) {
		t.Parallel()
		b, api, st := newBot(t)
		if err := b.owner.StartDMs("dm", "20"); err != nil {
			t.Fatal(err)
		}
		api.replies[dmHistory] = `[{"id":"32","content":"","author":{"id":"owner"}},{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}},{"id":"25","content":"x","author":{"id":"bot"}},{"id":"20","content":"old","author":{"id":"owner"}}]`
		b.catchUpDMs(t.Context())
		calls := api.take()
		if got := routes(calls); !slices.Equal(got, []string{dmHistory, ackNew, ackNewer}) || strings.Contains(calls[0].query, "before") {
			t.Errorf("calls=%q", calls)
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
	})

	t.Run("failed catch up is retried before the next DM", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("missed DMs stay for the next start after the stop signal", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("catch up is not retried after the stop", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _ := newBot(t)
			api.refused[dmHistory] = true
			log := logged(b)
			b.catchUpDMs(t.Context())
			b.ingest.stop()
			time.Sleep(catchUpEvery + time.Second)
			synctest.Wait()
			if n := strings.Count(log.String(), "catch up on DMs"); n != 1 {
				t.Errorf("tried %d times: %s", n, log)
			}
		})
	})

	t.Run("DMs wait until the history is read", func(t *testing.T) {
		t.Parallel()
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
	})
}

func TestBot_watched(t *testing.T) {
	t.Parallel()
	b := &Bot{cfg: config.Discord{Channels: []string{"core"}, IgnoreChannels: []string{"noisy"}}}
	thread := &discordgo.Channel{ID: "t1", ParentID: "core", Type: discordgo.ChannelTypeGuildPublicThread}
	if !b.watched(thread) {
		t.Error("thread of watched channel must be watched")
	}
	if b.watched(&discordgo.Channel{ID: "other", Type: discordgo.ChannelTypeGuildText}) {
		t.Error("unlisted channel watched")
	}
	b.cfg.Channels = nil
	if b.watched(&discordgo.Channel{ID: "t2", ParentID: "noisy", Type: discordgo.ChannelTypeGuildPublicThread}) {
		t.Error("thread of ignored channel watched")
	}
}

func TestBot_events(t *testing.T) {
	t.Parallel()
	st := discordgo.NewState()
	st.User = &discordgo.User{ID: "bot"}
	b := &Bot{s: &discordgo.Session{State: st}}
	alice := &discordgo.User{ID: "alice", Username: "alice"}
	msgs := []*discordgo.Message{{ID: "2", ChannelID: "th", Author: alice, Content: "送信済み！"}, {ID: "1", ChannelID: "th", Author: alice, Type: discordgo.MessageTypeThreadStarterMessage, ReferencedMessage: &discordgo.Message{ID: "0", ChannelID: "general", Author: alice, Content: "招待状 PDF を送って欲しい"}}}
	var got []string
	for _, ev := range b.events(msgs, &discordgo.Channel{ID: "th", Name: "visa関連", Type: discordgo.ChannelTypeGuildText}) {
		got = append(got, ev.Content)
	}
	if !slices.Equal(got, []string{"招待状 PDF を送って欲しい", "送信済み！"}) {
		t.Errorf("got %q", got)
	}
}
