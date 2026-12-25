package discordbot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

func TestChatGivesUpAtTheCallersDeadline(t *testing.T) {
	const (
		card     = "/channels/dm/messages/card"
		reaction = card + "/reactions/👀/@me"
	)
	item, question := store.Item{MessageID: "card"}, store.Question{MessageID: "card"}
	cases := []struct {
		name, route string
		call        func(context.Context, agent.Chat) error
	}{
		{"PostItem", postDM, func(ctx context.Context, c agent.Chat) error { _, err := c.PostItem(ctx, item); return err }},
		{"UpdateItem", "PATCH " + card, func(ctx context.Context, c agent.Chat) error { return c.UpdateItem(ctx, item) }},
		{"PostPlaceholder", postDM, func(ctx context.Context, c agent.Chat) error { _, err := c.PostPlaceholder(ctx, item); return err }},
		{"DeleteMessage", "DELETE " + card, func(ctx context.Context, c agent.Chat) error { return c.DeleteMessage(ctx, agent.OwnerDM, "card") }},
		{"PostQuestion", postDM, func(ctx context.Context, c agent.Chat) error { _, err := c.PostQuestion(ctx, question); return err }},
		{"UpdateQuestion", "PATCH " + card, func(ctx context.Context, c agent.Chat) error { return c.UpdateQuestion(ctx, question) }},
		{"PostMenu", postDM, func(ctx context.Context, c agent.Chat) error { return c.PostMenu(ctx, "") }},
		{"PostPicker", postDM, func(ctx context.Context, c agent.Chat) error { return c.PostPicker(ctx, agent.Picker{}) }},
		{"UpdatePicker", "PATCH " + card, func(ctx context.Context, c agent.Chat) error { return c.UpdatePicker(ctx, "card", agent.Picker{}) }},
		{"Send", postDM, func(ctx context.Context, c agent.Chat) error { return c.Send(ctx, agent.OwnerDM, "", "やあ") }},
		{"Ack", "PUT " + reaction, func(ctx context.Context, c agent.Chat) error { return c.Ack(ctx, agent.OwnerDM, "card") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api := newBareBot(t)
				stalled := make(chan struct{})
				api.stalled = map[string]chan struct{}{c.route: stalled}
				time.AfterFunc(time.Minute, func() { close(stalled) })
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err := c.call(ctx, b); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("err=%v", err)
				}
			})
		})
	}
}

func TestRepliesNeverNotifyAnyone(t *testing.T) {
	b, api, _ := newBot(t)
	to := agent.GuestDest("500", "99")
	const text = "@everyone @here <@&1> <@2>"
	if err := b.Send(t.Context(), to, "510", strings.Repeat(text+"\n", 100)); err != nil {
		t.Fatal(err)
	}
	q := store.Question{ID: 1, Text: text, ChannelID: "500", RequestID: "510", Member: "99", Guest: true, Options: []store.Option{{Label: text, Description: text}, {Label: "b", Description: "b"}}}
	if _, err := b.PostQuestion(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	calls := api.take()
	if len(calls) != 3 {
		t.Fatalf("calls=%q", calls)
	}
	for _, c := range calls {
		if c.route != "POST /channels/500/messages" || !strings.Contains(c.body, `"allowed_mentions":{"parse":[]`) || strings.Contains(c.body, `"replied_user":true`) {
			t.Errorf("a reply could notify people: %s", c.body)
		}
	}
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
		`{"message":"Missing Access","code":50001}`:     true,
		`{"message":"Internal","code":0}`:               false,
	} {
		b, api, _ := newBot(t)
		api.failed = map[string]string{remove: body}
		if err := b.DeleteMessage(t.Context(), agent.ChannelDest("500"), "m"); (err == nil) != gone {
			t.Errorf("%s: err=%v", body, err)
		}
	}
}
