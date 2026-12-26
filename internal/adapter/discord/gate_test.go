package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/store"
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

func TestBot_receive(t *testing.T) {
	t.Parallel()
	t.Run("standby holds without touching anything", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("held events run once in order", func(t *testing.T) {
		t.Parallel()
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
			if len(b.ingest.queue) != 2 || <-b.ingest.queue != (missed{}) {
				t.Error("a held READY must backfill once")
			}
			if in, ok := (<-b.ingest.queue).(finished); !ok || in.message.ID != "41" {
				t.Errorf("the answered request must be finished after the backfill: %+v", in)
			}
			b.receive(pressed(t, "i4", "item:1:reject"))
			only(t, api, callback("i4"))
		})
	})

	t.Run("standby drops what is too late", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("standby holds a limited number", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		b.receive(readyEvent())
		b.receive(pressed(t, "i1", "item:1:ack"))
		for i := range maxHeld + 10 {
			b.receive(said(t, strconv.Itoa(1000+i), "500", "g", "x"))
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
		if last := held[len(held)-1].event.Struct.(*discordgo.MessageCreate); last.ID != strconv.Itoa(1000+maxHeld+9) {
			t.Errorf("last=%s", last.ID)
		}
	})

	t.Run("closed version leaves the rest to the next", func(t *testing.T) {
		t.Parallel()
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
			old.owner.(*assistant.Assistant).LeaveWhenIdle(func() {})
			both(said(t, "30", "dm", "", "進めて"))
			both(&discordgo.Event{Type: "MESSAGE_CREATE", Struct: &discordgo.MessageCreate{Message: message("41", "500", "alice")}})
			both(pressed(t, "i2", "item:1:reject"))
			synctest.Wait()
			if calls := oldAPI.take(); len(calls) != 0 || len(old.ingest.queue) != 0 || cursorOf(oldState) != "" {
				t.Errorf("calls=%q ingest=%d cursor=%s", calls, len(old.ingest.queue), cursorOf(oldState))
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
	})

	t.Run("member is answered once when the mention arrives twice", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newMemberBot(t)
			b.openGate(t)
			b.receive(memberAsked(t))
			b.receive(memberAsked(t))
			b.ingestAll()
			if n := answers(api); n != 1 {
				t.Errorf("answered %d times", n)
			}
			if got := inboxOf(st); len(got) != 1 || got[0].ID != "41" || !got[0].Asked {
				t.Errorf("inbox=%+v", got)
			}
		})
	})

	t.Run("member mention during the switch is answered by the next version", func(t *testing.T) {
		t.Parallel()
		for name, takenBefore := range map[string]bool{"left by the old version": false, "answered by the old version": true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					old, oldAPI, oldState := newMemberBot(t)
					old.openGate(t)
					old.owner.(*assistant.Assistant).LeaveWhenIdle(func() {})
					old.receive(memberAsked(t))
					if n := answers(oldAPI); n != 0 || len(takenBy(oldState)) != 0 {
						t.Errorf("the closed version answered %d times", n)
					}

					next, api, st := newMemberBot(t)
					next.receive(memberAsked(t))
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
	})
}

func handOver(t *testing.T, from, to *store.Store) {
	t.Helper()
	var handed store.State
	from.View(func(s store.State) { handed = s })
	if err := to.Update(func(s *store.State) bool { *s = handed; return true }); err != nil {
		t.Fatal(err)
	}
}

func memberAsked(t *testing.T) *discordgo.Event {
	t.Helper()
	return gatewayEvent(t, "MESSAGE_CREATE", `{"id":"41","channel_id":"500","guild_id":"g","content":"調べて","author":{"id":"21"},"mentions":[{"id":"bot"}]}`)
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
	b.ingest.running.Go(b.ingestLoop)
	synctest.Wait()
	b.ingest.stop()
	b.ingest.running.Wait()
	b.ingest.ctx, b.ingest.stop = context.WithCancel(context.Background())
}

const ackMember = "PUT /channels/500/messages/41/reactions/👀/@me"

func count(api *fakeDiscord, route string) int {
	return len(slices.DeleteFunc(routes(api.take()), func(r string) bool { return r != route }))
}

func answers(api *fakeDiscord) int { return count(api, ackMember) }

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
