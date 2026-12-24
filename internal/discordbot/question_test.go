package discordbot

import (
	"strings"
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
			b.cfg.MemberIDs = []string{"21", "22"}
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
		b.cfg.MemberIDs = []string{"21"}
		addQuestion(t, st)
		addItem(t, st)
		for _, id := range []string{"ask:1:0", "item:1:ack", "perm:k:allow", "menu:!reset:confirm", "pick:k:select", "x"} {
			interact(b, pressInChannel("21", id))
			only(t, api, respond, `"type":4`, `"flags":64`, "オーナーだけ")
		}
	})
}

func TestOwnerQuestionInAChannelNamesTheOwner(t *testing.T) {
	b, api, _ := newBot(t)
	q := store.Question{ID: 1, Text: "q", ChannelID: "500", RequestID: "510"}
	if _, err := b.PostQuestion(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if c := only(t, api, "POST /channels/500/messages", `"message_id":"510"`, "オーナーだけ"); strings.Contains(c.body, "頼んだ人") {
		t.Errorf("body=%s", c.body)
	}
}

func TestQuestionWithoutItsChannelReachesNobody(t *testing.T) {
	b, api, _ := newBot(t)
	q := store.Question{ID: 1, Text: "q", Member: "21", MessageID: "m"}
	if _, err := b.PostQuestion(t.Context(), q); err == nil {
		t.Error("want error")
	}
	if err := b.UpdateQuestion(t.Context(), q); err == nil {
		t.Error("want error")
	}
	if err := b.DeleteMessage(t.Context(), agent.QuestionDest(q), "m"); err == nil {
		t.Error("want error")
	}
	if calls := api.take(); len(calls) != 0 {
		t.Errorf("calls=%q", calls)
	}
}

func TestDeletingAMessageOutOfReach(t *testing.T) {
	const remove = "DELETE /channels/500/messages/m"
	for body, gone := range map[string]bool{
		`{"message":"Unknown Message","code":10008}`:    true,
		`{"message":"Unknown Channel","code":10003}`:    true,
		`{"message":"Thread is archived","code":50083}`: true,
		`{"message":"Missing Access","code":50001}`:     false,
	} {
		b, api, _ := newBot(t)
		api.failed = map[string]string{remove: body}
		if err := b.DeleteMessage(t.Context(), agent.ChannelDest("500"), "m"); (err == nil) != gone {
			t.Errorf("%s: err=%v", body, err)
		}
	}
}
