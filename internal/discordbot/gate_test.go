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
	e, err := decodeEvent(json.RawMessage(fmt.Sprintf(`{"op":0,"t":%q,"d":%s}`, kind, data)))
	if err != nil {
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

func passing(b *Bot) *[]string {
	var passed []string
	b.pass = func(raw json.RawMessage) error {
		e, err := decodeEvent(raw)
		if err != nil {
			return err
		}
		switch ev := e.Struct.(type) {
		case *discordgo.InteractionCreate:
			passed = append(passed, "press "+ev.ID)
		case *discordgo.MessageCreate:
			passed = append(passed, "message "+ev.ID)
		}
		return nil
	}
	return &passed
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

func TestStandbyHoldsAndPassesWithoutTouchingAnything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		passed := passing(b)
		b.receive(pressed(t, "i1", "item:1:ack"), false)
		b.receive(said(t, "30", "dm", "", "進めて"), false)
		b.receive(pressed(t, "i2", "item:1:ack"), true)
		b.receive(&discordgo.Event{Type: "TYPING_START", Struct: &discordgo.TypingStart{}}, false)
		synctest.Wait()
		if calls := api.take(); len(calls) != 0 || cursorOf(st) != "" || firstItem(st).Status != store.StatusOpen {
			t.Errorf("calls=%q cursor=%s item=%+v", calls, cursorOf(st), firstItem(st))
		}
		if !slices.Equal(*passed, []string{"press i1", "message 30"}) {
			t.Errorf("passed=%q", *passed)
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
		b.receive(pressed(t, "i1", "unknown"), false)
		b.receive(readyEvent(), false)
		b.receive(pressed(t, "i2", "item:1:reject"), false)
		b.receive(said(t, "30", "dm", "", "a"), false)
		b.receive(pressed(t, "i3", "item:1:reject"), false)
		b.receive(pressed(t, "i2", "item:1:reject"), true)
		b.receive(said(t, "41", "500", "g", "!menu"), false)
		b.receive(said(t, "41", "500", "g", "!menu"), true)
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
		b.receive(pressed(t, "i4", "item:1:reject"), false)
		only(t, api, callback("i4"))
	})
}

func TestStandbyDropsWhatIsTooLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		b.receive(readyEvent(), false)
		b.receive(said(t, "41", "500", "g", "x"), false)
		b.receive(pressed(t, "old", "item:1:reject"), false)
		time.Sleep(respondWithin)
		b.receive(pressed(t, "new", "item:1:reject"), false)
		if n := len(b.gate.held); n != 3 {
			t.Errorf("held=%d", n)
		}
		time.Sleep(rememberFor)
		b.receive(readyEvent(), false)
		if n := len(b.gate.held); n != 1 {
			t.Errorf("held=%d", n)
		}
		b.receive(pressed(t, "late", "item:1:reject"), false)
		time.Sleep(respondWithin)
		b.receive(pressed(t, "last", "item:1:reject"), false)
		time.Sleep(respondWithin - time.Millisecond)
		api.take()
		b.openGate(t)
		only(t, api, callback("last"))
	})
}

func TestStandbyHoldsALimitedNumber(t *testing.T) {
	b, _, _ := newBot(t)
	b.receive(readyEvent(), false)
	b.receive(pressed(t, "i1", "item:1:ack"), false)
	for i := range maxHeld + 10 {
		b.receive(said(t, fmt.Sprint(1000+i), "500", "g", "x"), false)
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

func TestClosedVersionHandsEverythingOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addItem(t, st)
		passed := passing(b)
		b.openGate(t)
		b.receive(pressed(t, "i1", "item:1:reject"), true)
		b.receive(pressed(t, "i1", "item:1:reject"), false)
		only(t, api, callback("i1"))
		b.owner.(*agent.Agent).LeaveWhenIdle(func() {})
		b.receive(pressed(t, "i1", "item:1:reject"), false)
		b.receive(pressed(t, "i2", "item:1:ack"), false)
		b.receive(pressed(t, "i3", "item:1:ack"), true)
		b.receive(said(t, "41", "500", "g", "進めて"), false)
		synctest.Wait()
		if calls := api.take(); len(calls) != 0 || len(b.ingest) != 0 {
			t.Errorf("calls=%q ingest=%d", calls, len(b.ingest))
		}
		if !slices.Equal(*passed, []string{"press i1", "press i2", "message 41"}) {
			t.Errorf("passed=%q", *passed)
		}
		if b.owner.Take("i1") || firstItem(st).Status != store.StatusOpen {
			t.Error("the next version cannot tell what was taken")
		}
		if taken := takenBy(st); !slices.Equal(taken, []string{"i1"}) {
			t.Errorf("taken=%q", taken)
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

func TestPassedDMDoesNotOvertakeAnEarlierOne(t *testing.T) {
	b, api, st := newBot(t)
	api.replies[dmHistory] = `[{"id":"31","content":"b","author":{"id":"owner"}},{"id":"30","content":"a","author":{"id":"owner"}}]`
	b.openGate(t)
	b.receive(said(t, "31", "dm", "", "b"), true)
	b.receive(said(t, "30", "dm", "", "a"), false)
	got := slices.DeleteFunc(routes(api.take()), func(r string) bool { return r == dmHistory })
	if !slices.Equal(got, []string{ackNew, ackNewer}) || cursorOf(st) != "31" {
		t.Errorf("calls=%q cursor=%s", got, cursorOf(st))
	}
}

func TestPassedMessageDoesNotOvertakeAnEarlierOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		if err := b.inbox.SetCursor("500", "10"); err != nil {
			t.Fatal(err)
		}
		api.replies["GET /channels/500"] = coreChannel
		api.replies["GET /channels/500/messages"] = messagesJSON("42", "41")
		b.openGate(t)
		ev := func(id string) *discordgo.Event {
			return &discordgo.Event{Type: "MESSAGE_CREATE", Struct: &discordgo.MessageCreate{Message: message(id, "500", "alice")}}
		}
		b.receive(ev("42"), true)
		b.receive(ev("41"), false)
		b.receive(ev("42"), false)
		b.receive(ev("42"), true)
		b.ingesting.Go(b.ingestLoop)
		synctest.Wait()
		if got := eventIDs(inboxOf(st)); got != "41,42" {
			t.Errorf("inbox=%s", got)
		}
		b.stopIngest()
		b.ingesting.Wait()
	})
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

func answers(api *fakeDiscord) int {
	return len(slices.DeleteFunc(routes(api.take()), func(r string) bool { return r != ackMember }))
}

func TestMemberIsAnsweredOnceHoweverTheMentionArrives(t *testing.T) {
	for name, arrivals := range map[string][]bool{"own connection": {false}, "passed": {true}, "own first": {false, true}, "passed first": {true, false}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api, st := newMemberBot(t)
				b.openGate(t)
				for _, passed := range arrivals {
					b.receive(memberAsked(t, "41"), passed)
				}
				b.ingestAll()
				if n := answers(api); n != 1 {
					t.Errorf("answered %d times", n)
				}
				if got := inboxOf(st); len(got) != 1 || got[0].ID != "41" || !got[0].Asked {
					t.Errorf("inbox=%+v", got)
				}
			})
		})
	}
}

func TestMemberMentionDuringTheSwitchIsAnsweredByTheNextVersion(t *testing.T) {
	for name, takenBefore := range map[string]bool{"left by the old version": false, "answered by the old version": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, oldAPI, oldState := newMemberBot(t)
				passed := passing(old)
				old.openGate(t)
				old.owner.(*agent.Agent).LeaveWhenIdle(func() {})
				old.receive(memberAsked(t, "41"), false)
				if n := answers(oldAPI); n != 0 || !slices.Equal(*passed, []string{"message 41"}) || len(takenBy(oldState)) != 0 {
					t.Errorf("answered=%d passed=%q", n, *passed)
				}

				next, api, st := newMemberBot(t)
				next.receive(memberAsked(t, "41"), false)
				next.receive(memberAsked(t, "41"), true)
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
