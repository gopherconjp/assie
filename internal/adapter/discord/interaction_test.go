package discord

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/store"
)

const closeMemberCard = "PATCH /channels/500/messages/sent"

func addMemberQuestion(t *testing.T, st *store.Store) store.Question {
	t.Helper()
	addQuestion(t, st)
	var q store.Question
	if err := st.Update(func(s *store.State) bool {
		p := &s.Questions[0]
		p.ChannelID, p.Member, p.RequestID = "500", "21", "510"
		q = *p
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return q
}

func pressInChannel(user, customID string) *discordgo.InteractionCreate {
	i := pressOn("sent", "", customID)
	i.User, i.Member = nil, &discordgo.Member{User: &discordgo.User{ID: user}}
	i.GuildID, i.Message.ChannelID = "g", "500"
	return i
}

func TestBot_onInteraction(t *testing.T) {
	t.Parallel()
	t.Run("only owner can press", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("item buttons", func(t *testing.T) {
		t.Parallel()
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
				&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: "other", Value: "違う"}, &discordgo.TextInput{CustomID: "reason", Value: " 個人の話 "}}}))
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
	})

	t.Run("question buttons", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("old message buttons point to the new one", func(t *testing.T) {
		t.Parallel()
		b, api, st := newBot(t)
		addItem(t, st)
		for _, act := range []string{"ack", "reject"} {
			b.onInteraction(t.Context(), nil, pressOn("old", "owner", "item:1:"+act))
			only(t, api, respond, `"type":4`, `"flags":64`, "新しいメッセージ")
		}
		if it := firstItem(st); it.Status != store.StatusOpen {
			t.Errorf("item=%+v", it)
		}
	})

	t.Run("slow edit does not hold up the next press", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("item pressed while leaving is finished", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, st := newBot(t)
			addItem(t, st)
			if !b.owner.Accept() {
				t.Fatal("must accept")
			}
			left := false
			as[*assistant.Assistant](t, b.owner).LeaveWhenIdle(func() {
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
	})

	t.Run("member question buttons", func(t *testing.T) {
		t.Parallel()
		const post = "POST /channels/500/messages"
		for _, user := range []string{"21", "owner"} {
			synctest.Test(t, func(t *testing.T) {
				b, api, st := newBot(t)
				q := addMemberQuestion(t, st)
				if id, err := b.PostQuestion(t.Context(), q); err != nil || id != "sent" {
					t.Fatalf("id=%q err=%v", id, err)
				}
				only(t, api, post, `"message_id":"510"`, `"channel_id":"500"`, `"custom_id":"ask:1:1"`, "頼んだ人とオーナーだけ", `"allowed_mentions":{"parse":[]`)
				for _, other := range []string{"22", "99"} {
					interact(b, pressInChannel(other, "ask:1:1"))
					only(t, api, respond, `"type":4`, `"flags":64`, "頼んだ人とオーナーだけ")
				}
				interact(b, pressInChannel(user, "ask:1:1"))
				calls := api.take()
				if len(calls) != 2 || !called(calls, respond, `"type":6`) || !called(calls, closeMemberCard, `"name":"✅ v0.3.0"`, `"components":[]`) {
					t.Errorf("%s: calls=%q", user, calls)
				}
				interact(b, pressInChannel("21", "ask:1:0"))
				only(t, api, respond, `"type":4`, `"flags":64`, "もう終わっています")
			})
		}
	})

	t.Run("member cannot press the owners buttons", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			addQuestion(t, st)
			addItem(t, st)
			for _, id := range []string{"ask:1:0", "item:1:ack", "menu:reflect:press", "pick:k:select", "x"} {
				interact(b, pressInChannel("21", id))
				only(t, api, respond, `"type":4`, `"flags":64`, "オーナーだけ")
			}
		})
	})

	t.Run("member press counts once when it arrives twice", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			addMemberQuestion(t, st)
			b.openGate(t)
			b.receive(pressedInChannel(t, "i1", "21"))
			b.receive(pressedInChannel(t, "i1", "21"))
			synctest.Wait()
			calls := api.take()
			if !slices.Equal(routes(calls), []string{callback("i1"), closeMemberCard}) || !called(calls, callback("i1"), `"type":6`) {
				t.Errorf("calls=%q", calls)
			}
			if q := firstQuestion(st); q.Chosen == nil || *q.Chosen != 1 || q.ByOwner {
				t.Errorf("question=%+v", q)
			}
			left := false
			as[*assistant.Assistant](t, b.owner).LeaveWhenIdle(func() { left = true })
			if left {
				t.Error("left before the answer was worked on")
			}
		})
	})

	t.Run("member press during the switch counts once in the next version", func(t *testing.T) {
		t.Parallel()
		for name, takenBefore := range map[string]bool{"left by the old version": false, "taken by the old version": true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					old, oldAPI, oldState := newBot(t)
					addMemberQuestion(t, oldState)
					old.openGate(t)
					if takenBefore {
						old.owner.Take("i1")
					}
					as[*assistant.Assistant](t, old.owner).LeaveWhenIdle(func() {})
					old.receive(pressedInChannel(t, "i0", "22"))
					old.receive(pressedInChannel(t, "i1", "21"))
					synctest.Wait()
					if calls := oldAPI.take(); len(calls) != 0 || firstQuestion(oldState).Closed() {
						t.Errorf("the closed version acted: calls=%q", calls)
					}

					next, api, st := newBot(t)
					handOver(t, oldState, st)
					next.receive(pressedInChannel(t, "i0", "22"))
					next.receive(pressedInChannel(t, "i1", "21"))
					synctest.Wait()
					if calls := api.take(); len(calls) != 0 || firstQuestion(st).Closed() {
						t.Errorf("the waiting version acted: calls=%q", calls)
					}
					next.openGate(t)
					synctest.Wait()
					want := []string{callback("i0"), callback("i1"), closeMemberCard}
					if takenBefore {
						want = want[:1]
					}
					calls := api.take()
					if !slices.Equal(routes(calls), want) || !called(calls, callback("i0"), `"type":4`, "頼んだ人とオーナーだけ") {
						t.Errorf("calls=%q", calls)
					}
					if q := firstQuestion(st); q.Answered() == takenBefore {
						t.Errorf("question=%+v", q)
					}
				})
			})
		}
	})
}

func pressedInChannel(t *testing.T, id, user string) *discordgo.Event {
	t.Helper()
	return gatewayEvent(t, "INTERACTION_CREATE", fmt.Sprintf(`{"id":%q,"token":"t","type":3,"guild_id":"g","channel_id":"500","member":{"user":{"id":%q}},"message":{"id":"sent","channel_id":"500"},"data":{"custom_id":"ask:1:1","component_type":2}}`, id, user))
}

func firstQuestion(st *store.Store) store.Question {
	var q store.Question
	st.View(func(s store.State) { q = s.Questions[0] })
	return q
}
