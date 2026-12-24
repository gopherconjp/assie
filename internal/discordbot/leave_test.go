package discordbot

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

const (
	dmHistory = "GET /channels/dm/messages"
	ackNew    = "PUT /channels/dm/messages/30/reactions/👀/@me"
	ackNewer  = "PUT /channels/dm/messages/31/reactions/👀/@me"
)

func cursorOf(st *store.Store) string {
	var c string
	st.View(func(s store.State) { c = s.DMCursor })
	return c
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

func TestLeavingWaitsForTheBackfill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, in := newInboxBot(t, "", nil)
		api.replies["GET /guilds/g/channels"] = `[]`
		api.replies["GET /channels/500"] = coreChannel
		a := b.owner.(*agent.Agent)
		left := false
		in.LastSeenFunc = func() string {
			a.LeaveWhenIdle(func() { left = true })
			if left {
				t.Error("left in the middle of the backfill")
			}
			return ""
		}
		b.ingesting.Go(b.ingestLoop)
		b.ingest <- nil
		synctest.Wait()
		if !left {
			t.Error("did not leave after the backfill")
		}
		b.ingest <- nil
		b.ingest <- message("40", "500", "alice")
		synctest.Wait()
		if n := len(in.LastSeenCalls()); n != 1 || len(in.EnqueueCalls()) != 0 {
			t.Errorf("after leaving: %d backfills, enqueued %v", n, enqueued(in))
		}
		b.stopIngest()
		b.ingesting.Wait()
	})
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

func TestHandledMessagesDoNotKeepTheAgent(t *testing.T) {
	b, _, _ := newBot(t)
	help := message("40", "500", "owner")
	help.Content = agent.CommandHelp
	help.Mentions = append(help.Mentions, b.s.State.User)
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: help})
	b.onMessage(t.Context(), b.s, dmFrom("owner", agent.CommandHelp))
	left := false
	b.owner.(*agent.Agent).LeaveWhenIdle(func() { left = true })
	if !left {
		t.Error("a message that was already answered keeps the agent")
	}
}

func TestNothingIsTakenAfterLeaving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		addQuestion(t, st)
		left := false
		b.owner.(*agent.Agent).LeaveWhenIdle(func() { left = true })
		if !left {
			t.Fatal("the agent must be idle")
		}
		b.onMessage(t.Context(), b.s, dmFrom("owner", "進めて"))
		if calls := api.take(); len(calls) != 0 || cursorOf(st) != "" {
			t.Errorf("calls=%q cursor=%s", calls, cursorOf(st))
		}
		for _, id := range []string{"item:1:approve", "item:1:reject", "ask:1:1"} {
			b.onInteraction(t.Context(), nil, press("owner", id))
			synctest.Wait()
			only(t, api, respond, `"flags":64`, "入れ替えています")
		}
		if it := firstItem(st); it.Status != store.StatusOpen {
			t.Errorf("item=%+v", it)
		}
		m := message("40", "500", "owner")
		m.Mentions = append(m.Mentions, b.s.State.User)
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		if len(b.ingest) != 1 {
			t.Error("a mention must stay as a notification")
		}
	})
}

func TestItemPressedWhileLeavingIsFinished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _, st := newBot(t)
		addItem(t, st)
		if !b.owner.Accept() {
			t.Fatal("must accept")
		}
		left := false
		b.owner.(*agent.Agent).LeaveWhenIdle(func() {
			left = true
			if it := firstItem(st); it.Status != store.StatusDone {
				t.Errorf("left before the decision was saved: %+v", it)
			}
		})
		b.onInteraction(t.Context(), nil, press("owner", "item:1:ack"))
		b.owner.Release()
		synctest.Wait()
		if !left {
			t.Error("did not leave")
		}
	})
}
