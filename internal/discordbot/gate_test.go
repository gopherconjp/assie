package discordbot

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

func gatewayEvent(t *testing.T, kind, data string) *discordgo.Event {
	t.Helper()
	e := &discordgo.Event{Type: kind, Struct: &discordgo.MessageCreate{}}
	if kind == "INTERACTION_CREATE" {
		e.Struct = &discordgo.InteractionCreate{}
	}
	if err := json.Unmarshal([]byte(data), e.Struct); err != nil {
		t.Fatal(err)
	}
	return e
}

func readyEvent() *discordgo.Event {
	return &discordgo.Event{Type: "READY", Struct: &discordgo.Ready{User: &discordgo.User{ID: "bot"}}}
}

func pressed(t *testing.T, id, customID string) *discordgo.Event {
	t.Helper()
	return gatewayEvent(t, "INTERACTION_CREATE", fmt.Sprintf(`{"id":%q,"token":"t","type":3,"user":{"id":"owner"},"message":{"id":"board","channel_id":"dm"},"data":{"custom_id":%q,"component_type":2}}`, id, customID))
}

func said(t *testing.T, id, channelID, guildID, text string) *discordgo.Event {
	t.Helper()
	return gatewayEvent(t, "MESSAGE_CREATE", fmt.Sprintf(`{"id":%q,"channel_id":%q,"guild_id":%q,"content":%q,"author":{"id":"owner","username":"owner"},"mentions":[{"id":"bot"}]}`, id, channelID, guildID, text))
}

func (b *Bot) openGate(t *testing.T) {
	t.Helper()
	b.gate.open(func(a arrival) { b.handle(t.Context(), a) })
}

func takenBy(st *store.Store) []string {
	var ids []string
	st.View(func(s store.State) { ids = s.Taken })
	return ids
}

func callback(id string) string { return "POST /interactions/" + id + "/t/callback" }

func TestStandbyHoldsWithoutTouchingAnything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		b.receive(pressed(t, "i1", "item:1:ack"))
		b.receive(said(t, "30", "dm", "", "進めて"))
		b.receive(&discordgo.Event{Type: "TYPING_START", Struct: &discordgo.TypingStart{}})
		synctest.Wait()
		if calls := api.take(); len(calls) != 0 || cursorOf(st) != "" || firstItem(st).Status != store.StatusOpen {
			t.Errorf("calls=%q cursor=%s item=%+v", calls, cursorOf(st), firstItem(st))
		}
	})
}

func TestHeldEventsRunOnceInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		if err := b.owner.StartDMs("dm", "20"); err != nil {
			t.Fatal(err)
		}
		api.replies[dmHistory] = `[{"id":"30","content":"a","author":{"id":"owner"}}]`
		api.replies["GET /channels/500"] = coreChannel
		b.receive(pressed(t, "i1", "unknown"))
		b.receive(readyEvent())
		b.receive(pressed(t, "i2", "item:1:reject"))
		b.receive(said(t, "30", "dm", "", "a"))
		b.receive(pressed(t, "i3", "item:1:reject"))
		b.receive(said(t, "41", "500", "g", "!menu"))
		api.take()
		if !b.owner.Take("i1") {
			t.Fatal("must take")
		}
		b.openGate(t)
		synctest.Wait()
		got := routes(api.take())
		want := []string{callback("i2"), dmHistory, ackNew, callback("i3"), "GET /channels/500", "GET /channels/500/messages", "POST /channels/500/messages"}
		got = slices.DeleteFunc(got, func(r string) bool { return strings.Contains(r, "/reactions/") && r != ackNew })
		if !slices.Equal(got, want) {
			t.Errorf("calls=%q\nwant  %q", got, want)
		}
		if len(b.ingest) != 2 || <-b.ingest != (missed{}) {
			t.Error("a held READY must backfill once")
		}
		if in, ok := (<-b.ingest).(finished); !ok || in.message.ID != "41" {
			t.Errorf("the answered request must be finished after the backfill: %+v", in)
		}
		b.receive(pressed(t, "i4", "item:1:reject"))
		only(t, api, callback("i4"))
	})
}

func TestStandbyDropsWhatIsTooLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		b.receive(readyEvent())
		b.receive(said(t, "41", "500", "g", "x"))
		b.receive(pressed(t, "old", "item:1:reject"))
		time.Sleep(respondWithin)
		b.receive(pressed(t, "new", "item:1:reject"))
		if n := len(b.gate.held); n != 3 {
			t.Errorf("held=%d", n)
		}
		time.Sleep(rememberFor)
		b.receive(readyEvent())
		if n := len(b.gate.held); n != 1 {
			t.Errorf("held=%d", n)
		}
		b.receive(pressed(t, "late", "item:1:reject"))
		time.Sleep(respondWithin)
		b.receive(pressed(t, "last", "item:1:reject"))
		time.Sleep(respondWithin - time.Millisecond)
		api.take()
		b.openGate(t)
		only(t, api, callback("last"))
	})
}

func TestStandbyHoldsALimitedNumber(t *testing.T) {
	b, _, _ := newBot(t)
	b.receive(readyEvent())
	b.receive(pressed(t, "i1", "item:1:ack"))
	for i := range maxHeld + 10 {
		b.receive(said(t, fmt.Sprint(1000+i), "500", "g", "x"))
	}
	held := b.gate.held
	if len(held) != maxHeld {
		t.Fatalf("held=%d", len(held))
	}
	if _, ok := held[0].event.Struct.(*discordgo.Ready); !ok {
		t.Error("READY must stay")
	}
	if _, ok := held[1].event.Struct.(*discordgo.InteractionCreate); !ok {
		t.Error("presses must stay")
	}
	if last := held[len(held)-1].event.Struct.(*discordgo.MessageCreate); last.ID != fmt.Sprint(1000+maxHeld+9) {
		t.Errorf("last=%s", last.ID)
	}
}

func handOver(t *testing.T, from, to *store.Store) {
	t.Helper()
	var handed store.State
	from.View(func(s store.State) { handed = s })
	if err := to.Update(func(s *store.State) bool { *s = handed; return true }); err != nil {
		t.Fatal(err)
	}
}

func TestClosedVersionLeavesTheRestToTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, oldAPI, oldState := newBot(t)
		addItem(t, oldState)
		if err := old.inbox.SetCursor("500", "10"); err != nil {
			t.Fatal(err)
		}
		next, api, st := newBot(t)
		api.replies["GET /channels/500"] = coreChannel
		old.openGate(t)
		both := func(e *discordgo.Event) {
			old.receive(e)
			next.receive(e)
		}
		both(pressed(t, "i1", "item:1:reject"))
		only(t, oldAPI, callback("i1"))
		old.owner.(*agent.Agent).LeaveWhenIdle(func() {})
		both(said(t, "30", "dm", "", "進めて"))
		both(&discordgo.Event{Type: "MESSAGE_CREATE", Struct: &discordgo.MessageCreate{Message: message("41", "500", "alice")}})
		both(pressed(t, "i2", "item:1:reject"))
		synctest.Wait()
		if calls := oldAPI.take(); len(calls) != 0 || len(old.ingest) != 0 || cursorOf(oldState) != "" {
			t.Errorf("calls=%q ingest=%d cursor=%s", calls, len(old.ingest), cursorOf(oldState))
		}
		if taken := takenBy(oldState); !slices.Equal(taken, []string{"i1"}) {
			t.Errorf("taken=%q", taken)
		}

		handOver(t, oldState, st)
		next.openGate(t)
		next.ingestAll()
		if got := slices.DeleteFunc(routes(api.take()), func(r string) bool { return r != ackNew && !strings.HasSuffix(r, "/callback") }); !slices.Equal(got, []string{ackNew, callback("i2")}) {
			t.Errorf("calls=%q", got)
		}
		if got := eventIDs(inboxOf(st)); got != "41" || cursorOf(st) != "30" {
			t.Errorf("inbox=%s cursor=%s", got, cursorOf(st))
		}
	})
}

func TestBackfillSkipsRequestsOnlyInTheSameProcess(t *testing.T) {
	b, api, in := newInboxBot(t, "", map[string]string{"500": "10"})
	api.replies["GET /channels/500/messages"] = messagesJSON("42", "41")
	core := &discordgo.Channel{ID: "500", Name: "core", LastMessageID: "42"}
	b.onMessage(t.Context(), b.s, said(t, "41", "500", "g", "!menu").Struct.(*discordgo.MessageCreate))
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
}

func TestQuietConnectionIsNotTrusted(t *testing.T) {
	b, _, _ := newBot(t)
	for ago, want := range map[time.Duration]bool{0: false, quietFor - time.Second: false, quietFor + time.Second: true} {
		b.s.LastHeartbeatAck = time.Now().Add(-ago)
		if got := b.quiet(); got != want {
			t.Errorf("%s: %v", ago, got)
		}
	}
}

func TestCloseDoesNotWaitForAStuckConnection(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	b.s.Lock()
	defer b.s.Unlock()
	done := make(chan error, 1)
	go func() { done <- b.Close() }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the stuck connection must be reported")
		}
	case <-time.After(2 * closeWithin):
		t.Error("Close is stuck")
	}
}

func memberAsked(t *testing.T, id string) *discordgo.Event {
	t.Helper()
	return gatewayEvent(t, "MESSAGE_CREATE", fmt.Sprintf(`{"id":%q,"channel_id":"500","guild_id":"g","content":"調べて","author":{"id":"21"},"mentions":[{"id":"bot"}]}`, id))
}

func newMemberBot(t *testing.T) (*Bot, *fakeDiscord, *store.Store) {
	t.Helper()
	b, api, st := newBot(t)
	b.cfg.MemberIDs = []string{"21"}
	if err := b.inbox.SetCursor("500", "10"); err != nil {
		t.Fatal(err)
	}
	api.replies["GET /channels/500"] = coreChannel
	api.replies["GET /channels/500/messages"] = `[{"id":"41","channel_id":"500","content":"調べて","author":{"id":"21"},"mentions":[{"id":"bot"}]}]`
	return b, api, st
}

func (b *Bot) ingestAll() {
	b.ingesting.Go(b.ingestLoop)
	synctest.Wait()
	b.stopIngest()
	b.ingesting.Wait()
}

const ackMember = "PUT /channels/500/messages/41/reactions/👀/@me"

func count(api *fakeDiscord, route string) int {
	return len(slices.DeleteFunc(routes(api.take()), func(r string) bool { return r != route }))
}

func answers(api *fakeDiscord) int { return count(api, ackMember) }

func TestMemberIsAnsweredOnceWhenTheMentionArrivesTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newMemberBot(t)
		b.openGate(t)
		b.receive(memberAsked(t, "41"))
		b.receive(memberAsked(t, "41"))
		b.ingestAll()
		if n := answers(api); n != 1 {
			t.Errorf("answered %d times", n)
		}
		if got := inboxOf(st); len(got) != 1 || got[0].ID != "41" || !got[0].Asked {
			t.Errorf("inbox=%+v", got)
		}
	})
}

func TestMemberMentionDuringTheSwitchIsAnsweredByTheNextVersion(t *testing.T) {
	for name, takenBefore := range map[string]bool{"left by the old version": false, "answered by the old version": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, oldAPI, oldState := newMemberBot(t)
				old.openGate(t)
				old.owner.(*agent.Agent).LeaveWhenIdle(func() {})
				old.receive(memberAsked(t, "41"))
				if n := answers(oldAPI); n != 0 || len(takenBy(oldState)) != 0 {
					t.Errorf("the closed version answered %d times", n)
				}

				next, api, st := newMemberBot(t)
				next.receive(memberAsked(t, "41"))
				if n := answers(api); n != 0 || len(takenBy(st)) != 0 {
					t.Errorf("the waiting version answered %d times", n)
				}
				want := 1
				if takenBefore {
					next.owner.Take("41")
					want = 0
				}
				next.openGate(t)
				next.ingestAll()
				if n := answers(api); n != want {
					t.Errorf("answered %d times, want %d", n, want)
				}
				if got := inboxOf(st); len(got) != 1 || got[0].Asked == takenBefore {
					t.Errorf("inbox=%+v", got)
				}
			})
		})
	}
}

func TestStartHandlesWhatCameBeforeReadyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		b.open = func() error { return nil }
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
		b.stopIngest()
		b.ingesting.Wait()
	})
}

func TestFirstStartDoesNotRunOldDMs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		b.open = func() error { return nil }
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
		b.stopIngest()
		b.ingesting.Wait()
	})
}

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
		b.ingest <- missed{}
		synctest.Wait()
		if !left {
			t.Error("did not leave after the backfill")
		}
		b.ingest <- missed{}
		b.ingest <- arrived{message("40", "500", "alice")}
		synctest.Wait()
		if n := len(in.LastSeenCalls()); n != 1 || len(in.EnqueueCalls()) != 0 {
			t.Errorf("after leaving: %d backfills, enqueued %v", n, enqueued(in))
		}
		b.stopIngest()
		b.ingesting.Wait()
	})
}

func TestHandledMessagesDoNotKeepTheAgent(t *testing.T) {
	b, _, _ := newBot(t)
	help := message("40", "500", "owner")
	help.Content = agent.CommandMenu
	help.Mentions = append(help.Mentions, b.s.State.User)
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: help})
	b.onMessage(t.Context(), b.s, dmFrom("owner", agent.CommandMenu))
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
