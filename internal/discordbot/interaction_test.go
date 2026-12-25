package discordbot

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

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

func TestMemberQuestionButtons(t *testing.T) {
	const (
		post = "POST /channels/500/messages"
		edit = "PATCH /channels/500/messages/sent"
	)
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
			if len(calls) != 2 || !called(calls, respond, `"type":6`) || !called(calls, edit, `"name":"✅ v0.3.0"`, `"components":[]`) {
				t.Errorf("%s: calls=%q", user, calls)
			}
			interact(b, pressInChannel("21", "ask:1:0"))
			only(t, api, respond, `"type":4`, `"flags":64`, "もう終わっています")
		})
	}
}

func TestMemberCannotPressTheOwnersButtons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		addQuestion(t, st)
		addItem(t, st)
		for _, id := range []string{"ask:1:0", "item:1:ack", "perm:k:allow", "menu:reflect:press", "pick:k:select", "x"} {
			interact(b, pressInChannel("21", id))
			only(t, api, respond, `"type":4`, `"flags":64`, "オーナーだけ")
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

const closeMemberCard = "PATCH /channels/500/messages/sent"

func TestMemberPressCountsOnceWhenItArrivesTwice(t *testing.T) {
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
		b.owner.(*agent.Agent).LeaveWhenIdle(func() { left = true })
		if left {
			t.Error("left before the answer was worked on")
		}
	})
}

func TestMemberPressDuringTheSwitchCountsOnceInTheNextVersion(t *testing.T) {
	for name, takenBefore := range map[string]bool{"left by the old version": false, "taken by the old version": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, oldAPI, oldState := newBot(t)
				addMemberQuestion(t, oldState)
				old.openGate(t)
				if takenBefore {
					old.owner.Take("i1")
				}
				old.owner.(*agent.Agent).LeaveWhenIdle(func() {})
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
}
