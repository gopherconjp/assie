package discordbot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

const coreHistory = "GET /channels/500/messages"

type heldRequests struct {
	OwnerActions
	msgs map[string]agent.Msg
}

func (h heldRequests) Converse(_ context.Context, m agent.Msg) error {
	h.msgs[m.ID] = m
	return nil
}

func newRequestBot(t *testing.T, ids ...string) (*Bot, *fakeDiscord, *store.Store, map[string]agent.Msg) {
	t.Helper()
	b, api, st := newBot(t)
	if err := b.inbox.SetCursor("500", "10"); err != nil {
		t.Fatal(err)
	}
	api.replies["GET /channels/500"] = coreChannel
	api.replies["GET /guilds/g/channels"] = fmt.Sprintf(`[{"id":"500","name":"core","last_message_id":%q}]`, ids[0])
	api.replies["GET /guilds/g/threads/active"] = `{"threads":[]}`
	api.replies[coreHistory] = messagesJSON(ids...)
	held := heldRequests{b.owner, map[string]agent.Msg{}}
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

func TestOnlyUnfinishedRequestsAreReadAfterARestart(t *testing.T) {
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
			synctest.Test(t, func(t *testing.T) {
				b, api, st, held := newRequestBot(t, c.history...)
				b.ask(t, c.asks...)
				for _, id := range c.finishes {
					held[id].Done()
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
}

func TestFinishedRequestReadsOnlyWhatCameBeforeIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, _, held := newRequestBot(t, "40")
		b.ask(t, "41")
		api.take()
		held["41"].Done()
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
}

func TestReconnectDoesNotReadARunningRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _, st, _ := newRequestBot(t, "41")
		b.ask(t, "41")
		b.onReady()
		b.ingestAll()
		if got := eventIDs(inboxOf(st)); got != "" || b.inbox.Cursor("500") != "10" {
			t.Errorf("inbox=%s cursor=%s", got, b.inbox.Cursor("500"))
		}
	})
}

func TestUnreadMessagesAreNotSkippedWhenTheyCannotBeRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st, held := newRequestBot(t, "41", "40")
		b.ask(t, "41")
		api.refused[coreHistory] = true
		held["41"].Done()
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
		if got := eventIDs(inboxOf(st)); got != "40" {
			t.Errorf("inbox=%s", got)
		}
	})
}

func TestRequestFinishedWhileStoppingIsNotReadAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st, held := newRequestBot(t, "41")
		b.ask(t, "41")
		b.ingest <- arrived{message("50", "500", "alice")}
		held["41"].Done()
		b.stopIngest()
		b.ingesting.Go(b.ingestLoop)
		b.ingesting.Wait()
		if got := b.inbox.Cursor("500"); got != "41" {
			t.Errorf("cursor=%s", got)
		}
		b.restarted(t, api).backfill()
		if got := eventIDs(inboxOf(st)); got != "" {
			t.Errorf("inbox=%s", got)
		}
	})
}

func TestFinishedRequestsAreForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _, _, held := newRequestBot(t, "42")
		b.ask(t, "41", "42")
		held["41"].Done()
		b.ingestAll()
		if b.requests.has("41") || !b.requests.has("42") {
			t.Errorf("kept=%+v", b.requests.kept)
		}
	})
}
