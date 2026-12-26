package discord

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/store"
)

const coreHistory = "GET /channels/500/messages"

type heldRequests struct {
	OwnerActions
	msgs map[string]assistant.Msg
}

func (h heldRequests) Converse(_ context.Context, m assistant.Msg) error {
	h.msgs[m.ID] = m
	return nil
}

func newRequestBot(t *testing.T, ids ...string) (*Bot, *fakeDiscord, *store.Store, map[string]assistant.Msg) {
	t.Helper()
	b, api, st := newBot(t)
	if err := b.inbox.SetCursor("500", "10"); err != nil {
		t.Fatal(err)
	}
	api.replies["GET /channels/500"] = coreChannel
	api.replies["GET /guilds/g/channels"] = fmt.Sprintf(`[{"id":"500","name":"core","last_message_id":%q}]`, ids[0])
	api.replies["GET /guilds/g/threads/active"] = `{"threads":[]}`
	api.replies[coreHistory] = messagesJSON(ids...)
	held := heldRequests{b.owner, map[string]assistant.Msg{}}
	b.owner = held
	return b, api, st, held.msgs
}

func (b *Bot) ask(t *testing.T, ids ...string) {
	t.Helper()
	for _, id := range ids {
		b.onMessage(t.Context(), b.s, said(t, id, "500", "g", "進めて").Struct.(*discordgo.MessageCreate))
	}
}

func (b *Bot) restarted(t *testing.T, api *fakeDiscord) *Bot {
	t.Helper()
	next, _ := newBareBot(t)
	next.s.Client.Transport = api
	next.inbox, next.owner = b.inbox, b.owner
	return next
}

func TestBot_settleRequests(t *testing.T) {
	t.Parallel()
	t.Run("only unfinished requests are read after a restart", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name          string
			history, asks []string
			finishes      []string
			inbox, cursor string
		}{
			{"finished", []string{"41"}, []string{"41"}, []string{"41"}, "", "41"},
			{"cut off", []string{"41"}, []string{"41"}, nil, "41", "10"},
			{"finished after an unread message", []string{"41", "40"}, []string{"41"}, []string{"41"}, "40", "41"},
			{"finished before the one cut off", []string{"42", "41"}, []string{"41", "42"}, []string{"41"}, "42", "41"},
			{"overtook the one cut off", []string{"42", "41"}, []string{"41", "42"}, []string{"42"}, "41,42", "10"},
			{"finished in another order", []string{"42", "41"}, []string{"41", "42"}, []string{"42", "41"}, "", "42"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, st, held := newRequestBot(t, c.history...)
					b.ask(t, c.asks...)
					for _, id := range c.finishes {
						held[id].Done(true)
					}
					b.ingestAll()
					if got := b.inbox.Cursor("500"); got != c.cursor {
						t.Errorf("cursor=%s", got)
					}
					b.restarted(t, api).backfill()
					if got := eventIDs(inboxOf(st)); got != c.inbox {
						t.Errorf("inbox=%s", got)
					}
				})
			})
		}
	})

	t.Run("finished request reads only what came before it", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _, held := newRequestBot(t, "40")
			b.ask(t, "41")
			api.take()
			held["41"].Done(true)
			b.ingestAll()
			var queries []string
			for _, c := range api.take() {
				if c.route == coreHistory {
					queries = append(queries, c.query)
				}
			}
			if len(queries) != 1 || !strings.Contains(queries[0], "before=41") {
				t.Errorf("queries=%q", queries)
			}
		})
	})

	t.Run("reconnect does not read a running request", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, st, _ := newRequestBot(t, "41")
			b.ask(t, "41")
			b.onReady()
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("500") != "10" {
				t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("500"))
			}
		})
	})

	t.Run("unread messages are not skipped when they cannot be read", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st, held := newRequestBot(t, "41", "40")
			b.ask(t, "41")
			api.refused[coreHistory] = true
			held["41"].Done(true)
			b.ingesting.Go(b.ingestLoop)
			synctest.Wait()
			if got := b.inbox.Cursor("500"); got != "10" {
				t.Errorf("cursor=%s", got)
			}
			api.refused[coreHistory] = false
			b.onReady()
			synctest.Wait()
			b.stopIngest()
			b.ingesting.Wait()
			if got := eventIDs(inboxOf(st)); got != "40" || b.inbox.Cursor("500") != "41" {
				t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("500"))
			}
		})
	})

	t.Run("closing finishes what is left in order", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			before        []intake
			inbox, cursor string
		}{
			"only the request":            {nil, "", "41"},
			"after a message in a thread": {[]intake{arrived{message("35", "600", "alice")}}, "35", "41"},
			"after a missed reconnect":    {[]intake{missed{}}, "", "10"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, st, held := newRequestBot(t, "41")
					api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
					b.ask(t, "41")
					for _, in := range c.before {
						b.ingest <- in
					}
					held["41"].Done(true)
					b.leave()
					b.ingesting.Go(b.ingestLoop)
					if err := b.Close(); err != nil {
						t.Error(err)
					}
					if got := eventIDs(inboxOf(st)); got != c.inbox || b.inbox.Cursor("500") != c.cursor {
						t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("500"))
					}
				})
			})
		}
	})

	t.Run("closing does not wait for a stuck read", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _, held := newRequestBot(t, "41")
			b.ask(t, "41")
			api.stalled = map[string]chan struct{}{coreHistory: make(chan struct{})}
			held["41"].Done(true)
			b.ingesting.Go(b.ingestLoop)
			start := time.Now()
			if err := b.Close(); err != nil {
				t.Error(err)
			}
			if took := time.Since(start); took != closeWithin || b.inbox.Cursor("500") != "10" {
				t.Errorf("took=%s cursor=%s", took, b.inbox.Cursor("500"))
			}
		})
	})

	t.Run("slow read still finishes the request", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _, held := newRequestBot(t, "41")
			b.ask(t, "41")
			wait := make(chan struct{})
			api.stalled = map[string]chan struct{}{coreHistory: wait}
			held["41"].Done(true)
			b.ingesting.Go(b.ingestLoop)
			time.Sleep(2 * closeWithin)
			close(wait)
			synctest.Wait()
			if got := b.inbox.Cursor("500"); got != "41" {
				t.Errorf("cursor=%s", got)
			}
			b.stopIngest()
			b.ingesting.Wait()
		})
	})

	t.Run("unanswered request is read as a notification", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, st, held := newRequestBot(t, "41")
			b.ask(t, "41", "42")
			held["41"].Done(false)
			held["42"].Done(true)
			b.ingestAll()
			if got := eventIDs(inboxOf(st)); got != "41" || b.inbox.Cursor("500") != "42" {
				t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("500"))
			}
		})
	})

	t.Run("finished forum post gets a cursor behind the last seen", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _ := newBot(t)
			if err := b.inbox.SetCursor("500", "650"); err != nil {
				t.Fatal(err)
			}
			api.replies["GET /channels/600"] = `{"id":"600","name":"投稿","parent_id":"500","type":11}`
			b.onMessage(t.Context(), b.s, said(t, "600", "600", "g", assistant.CommandMenu).Struct.(*discordgo.MessageCreate))
			b.ingestAll()
			if got := b.inbox.Cursor("600"); got != "600" {
				t.Errorf("cursor=%s", got)
			}
		})
	})
}

func Test_requests_forget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _, _, held := newRequestBot(t, "42")
		b.ask(t, "41", "42")
		held["41"].Done(true)
		b.ingestAll()
		if b.requests.has("41") || !b.requests.has("42") {
			t.Errorf("kept=%+v", b.requests.kept)
		}
	})
}

func TestBot_settleRequest(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	b.ingestCtx = stopped
	if err := b.settleRequest(message("41", "500", "99")); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "settle request: ") {
		t.Errorf("err=%v", err)
	}
}
