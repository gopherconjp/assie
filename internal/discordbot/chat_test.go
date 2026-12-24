package discordbot

import (
	"context"
	"errors"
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
