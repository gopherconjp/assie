package discordbot

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/store"
)

func TestOwnerIsAnsweredWhileStopping(t *testing.T) {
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
		{"reflect", say("!reflect"), []string{ack}},
		{"mode", say("!mode"), []string{postDM}},
		{"request", say("進めて"), []string{ack}},
		{"reply to a question", func(ctx context.Context, b *Bot) {
			m := dmFrom("owner", "v0.3.0 で")
			m.ReferencedMessage = &discordgo.Message{ID: "question", ChannelID: "dm", Author: &discordgo.User{ID: "bot"}}
			b.onMessage(ctx, b.s, m)
		}, []string{ack, "PATCH /channels/dm/messages/question"}},
		{"answer", func(ctx context.Context, b *Bot) { b.onInteraction(ctx, nil, pressOn("question", "owner", "ask:1:1")) }, []string{respond, "PATCH /channels/dm/messages/question"}},
		{"item", pressed("item:1:ack"), []string{respond}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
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
}

func TestPickIsAppliedWhileStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		id := openModePicker(t, b, api)
		ctx, stop := context.WithCancel(t.Context())
		stop()
		interact(ctx, b, selectOn("owner", id, "0"))
		calls := api.take()
		if len(calls) != 2 || !called(calls, respond, `"type":6`) || !called(calls, editBoard, "切り替えました") {
			t.Errorf("calls=%q", calls)
		}
		if modeOf(st) == "" {
			t.Error("the mode must be saved")
		}
	})
}
