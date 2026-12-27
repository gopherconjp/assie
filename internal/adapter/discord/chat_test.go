package discord

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	boardCard = "/channels/dm/messages/card"
	ackCard   = "PUT " + boardCard + "/reactions/👀/@me"
)

func missingDest(t *testing.T, call func(*Bot) error) {
	t.Helper()
	b, api, _ := newBot(t)
	if err := call(b); !errors.Is(err, talk.ErrNoPlace) {
		t.Errorf("err=%v", err)
	}
	if calls := api.take(); len(calls) != 0 {
		t.Errorf("calls=%q", calls)
	}
}

func givesUpAtDeadline(t *testing.T, route string, call func(context.Context, assistant.Chat) error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b, api := newBareBot(t)
		stalled := make(chan struct{})
		api.stalled = map[string]chan struct{}{route: stalled}
		time.AfterFunc(time.Minute, func() { close(stalled) })
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := call(ctx, b); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err=%v", err)
		}
	})
}

func TestBot_Send(t *testing.T) {
	t.Parallel()
	t.Run("splits and replies", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		if err := b.Send(t.Context(), talk.OwnerDM, "", "やあ"); err != nil {
			t.Fatal(err)
		}
		if c := only(t, api, "POST /channels/dm/messages", `"content":"やあ"`, `"allowed_mentions":{"parse":[]`); strings.Contains(c.body, "message_reference") {
			t.Errorf("body=%s", c.body)
		}
		long := strings.Repeat("x", 1900) + "y"
		if err := b.Send(t.Context(), talk.Channel("500"), "9", long); err != nil {
			t.Fatal(err)
		}
		calls := api.take()
		if !slices.Equal(routes(calls), []string{"POST /channels/500/messages", "POST /channels/500/messages"}) {
			t.Fatalf("calls=%q", calls)
		}
		for _, p := range []string{`"message_id":"9"`, `"channel_id":"500"`, `"fail_if_not_exists":false`} {
			if !strings.Contains(calls[0].body, p) {
				t.Errorf("missing %s", p)
			}
		}
		if strings.Contains(calls[1].body, "message_reference") || !strings.Contains(calls[1].body, `"content":"y"`) {
			t.Errorf("only the first part replies: %s", calls[1].body)
		}
		api.garbled = `"content":"y"`
		if err := b.Send(t.Context(), talk.Channel("500"), "", long); !errors.Is(err, assistant.ErrPartlySent) || !strings.Contains(err.Error(), "Missing Access") {
			t.Errorf("err=%v", err)
		}
		api.refused["POST /channels/500/messages"] = true
		if err := b.Send(t.Context(), talk.Channel("500"), "", long); err == nil || strings.Count(err.Error(), "Missing Access") != 2 || errors.Is(err, assistant.ErrPartlySent) {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("long results sent at once do not mix in a channel", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		allStarted := make(chan struct{})
		api.stalled = map[string]chan struct{}{"POST /channels/500/messages": allStarted}
		var sending sync.WaitGroup
		for _, text := range []string{"a", "b", "c", "d"} {
			sending.Go(func() {
				if err := b.Send(t.Context(), talk.Channel("500"), "", strings.Repeat(text, 1900*3)); err != nil {
					t.Error(err)
				}
			})
		}
		time.Sleep(100 * time.Millisecond)
		close(allStarted)
		sending.Wait()
		calls := api.take()
		if len(calls) != 12 {
			t.Fatalf("calls=%d", len(calls))
		}
		for i := range calls {
			if first := calls[i-i%3]; calls[i].body != first.body {
				t.Errorf("part %d belongs to another text", i)
			}
		}
	})

	t.Run("a short reply does not wait for a long one", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newBot(t)
		defer b.conn.sending.lock("500")()
		sent := make(chan error, 1)
		go func() { sent <- b.Send(t.Context(), talk.Channel("500"), "9", "やあ") }()
		select {
		case err := <-sent:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the event handler would stop until the long reply ends")
		}
	})

	t.Run("notifies nobody", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		if err := b.Send(t.Context(), talk.Guest("500", "99"), "510", strings.Repeat(mentionAll+"\n", 100)); err != nil {
			t.Fatal(err)
		}
		notifiesNobody(t, api, 2)
	})

	t.Run("without a destination", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error { return b.Send(t.Context(), talk.Place{}, "", "やあ") })
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error { return c.Send(ctx, talk.OwnerDM, "", "やあ") })
	})
}

const mentionAll = "@everyone @here <@&1> <@2>"

func notifiesNobody(t *testing.T, api *fakeDiscord, posts int) {
	t.Helper()
	calls := api.take()
	if len(calls) != posts {
		t.Fatalf("calls=%q", calls)
	}
	for _, c := range calls {
		if c.route != "POST /channels/500/messages" || !strings.Contains(c.body, `"allowed_mentions":{"parse":[]`) || strings.Contains(c.body, `"replied_user":true`) {
			t.Errorf("a reply could notify people: %s", c.body)
		}
	}
}

func TestBot_PostQuestion(t *testing.T) {
	t.Parallel()
	t.Run("routine question shows what follows", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		q := store.Question{ID: 1, Text: "q", Routine: "monitor", Then: "はいならマージ", Options: []store.Option{{Label: "はい", Description: "x"}, {Label: "いいえ", Description: "y"}}}
		if _, err := b.PostQuestion(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		only(t, api, "POST /channels/dm/messages", `"title":"ルーティン「monitor」からの質問"`, `"name":"答えのあとにすること","value":"`+"```\\nはいならマージ\\n```"+`"`, "このメッセージに返信")
	})

	t.Run("owner question in a channel names the owner", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		q := store.Question{ID: 1, Text: "q", ChannelID: "500", RequestID: "510"}
		if _, err := b.PostQuestion(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		if c := only(t, api, "POST /channels/500/messages", `"message_id":"510"`, "オーナーだけ"); strings.Contains(c.body, "頼んだ人") {
			t.Errorf("body=%s", c.body)
		}
	})

	t.Run("notifies nobody", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		q := store.Question{ID: 1, Text: mentionAll, ChannelID: "500", RequestID: "510", Member: "99", Guest: true, Options: []store.Option{{Label: mentionAll, Description: mentionAll}, {Label: "b", Description: "b"}}}
		if _, err := b.PostQuestion(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		notifiesNobody(t, api, 1)
	})

	t.Run("without its channel", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error {
			_, err := b.PostQuestion(t.Context(), lostQuestion)
			return err
		})
	})

	t.Run("reports errors", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.refused[postDM] = true
		if id, err := b.PostQuestion(t.Context(), store.Question{MessageID: "board", Text: "q"}); err == nil || id != "" || !strings.Contains(err.Error(), "post question") {
			t.Errorf("id=%q err=%v", id, err)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error {
			_, err := c.PostQuestion(ctx, store.Question{MessageID: "card"})
			return err
		})
	})
}

var lostQuestion = store.Question{ID: 1, Text: "q", Member: "21", MessageID: "m"}

func TestBot_DeleteMessage(t *testing.T) {
	t.Parallel()
	t.Run("a message already gone is done", func(t *testing.T) {
		t.Parallel()
		const deleteOld = "DELETE /channels/dm/messages/old"
		b, api, _ := newBot(t)
		if err := b.DeleteMessage(t.Context(), talk.OwnerDM, "old"); err != nil {
			t.Error(err)
		}
		only(t, api, deleteOld)
		api.failed = map[string]string{deleteOld: `{"message":"Unknown Message","code":10008}`}
		if err := b.DeleteMessage(t.Context(), talk.OwnerDM, "old"); err != nil {
			t.Errorf("a message already gone is done: %v", err)
		}
		api.failed[deleteOld] = `{"message":"Internal","code":0}`
		if err := b.DeleteMessage(t.Context(), talk.OwnerDM, "old"); err == nil {
			t.Error("want the API error")
		}
	})

	t.Run("deleting a message out of reach", func(t *testing.T) {
		t.Parallel()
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
			if err := b.DeleteMessage(t.Context(), talk.Channel("500"), "m"); (err == nil) != gone {
				t.Errorf("%s: err=%v", body, err)
			}
		}
	})

	t.Run("without its channel", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error {
			return b.DeleteMessage(t.Context(), question.PlaceOf(lostQuestion), "m")
		})
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, "DELETE "+boardCard, func(ctx context.Context, c assistant.Chat) error {
			return c.DeleteMessage(ctx, talk.OwnerDM, "card")
		})
	})
}

func TestBot_PostItem(t *testing.T) {
	t.Parallel()
	t.Run("buttons and errors", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		it := store.Item{ID: 7, MessageID: "board", Kind: store.KindTask, Status: store.StatusOpen, Title: "題"}
		if id, err := b.PostItem(t.Context(), it); err != nil || id != "sent" {
			t.Errorf("id=%q err=%v", id, err)
		}
		only(t, api, postDM, `"title":"#7 題"`, `"custom_id":"item:7:approve"`, `"allowed_mentions":{"parse":[]`)
		api.refused[postDM] = true
		if id, err := b.PostItem(t.Context(), it); err == nil || id != "" || !strings.Contains(err.Error(), "post item") {
			t.Errorf("id=%q err=%v", id, err)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error {
			_, err := c.PostItem(ctx, store.Item{MessageID: "card"})
			return err
		})
	})
}

func TestBot_UpdateItem(t *testing.T) {
	t.Parallel()
	t.Run("closes the card and reports errors", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		it := store.Item{ID: 7, MessageID: "board", Kind: store.KindTask, Status: store.StatusDone, Title: "題"}
		if err := b.UpdateItem(t.Context(), it); err != nil {
			t.Error(err)
		}
		only(t, api, editBoard, `"title":"#7 題"`, `"components":[]`)
		api.refused[editBoard] = true
		if err := b.UpdateItem(t.Context(), it); err == nil || !strings.Contains(err.Error(), "edit item") {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, "PATCH "+boardCard, func(ctx context.Context, c assistant.Chat) error {
			return c.UpdateItem(ctx, store.Item{MessageID: "card"})
		})
	})
}

func TestBot_PostPlaceholder(t *testing.T) {
	t.Parallel()
	t.Run("has no buttons", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		if id, err := b.PostPlaceholder(t.Context(), store.Item{ID: 7, Title: "題"}); err != nil || id != "sent" {
			t.Errorf("id=%q err=%v", id, err)
		}
		if c := only(t, api, postDM, `"title":"#7 題"`, "出し直しています"); strings.Contains(c.body, "custom_id") {
			t.Errorf("a placeholder must not have buttons: %s", c.body)
		}
		api.refused[postDM] = true
		if id, err := b.PostPlaceholder(t.Context(), store.Item{}); err == nil || id != "" {
			t.Errorf("id=%q err=%v", id, err)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error {
			_, err := c.PostPlaceholder(ctx, store.Item{MessageID: "card"})
			return err
		})
	})
}

func TestBot_Ack(t *testing.T) {
	t.Parallel()
	t.Run("DM and channel", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		for place, to := range map[talk.Place]string{talk.OwnerDM: "dm", talk.Channel("500"): "500"} {
			if err := b.Ack(t.Context(), place, "9"); err != nil {
				t.Error(err)
			}
			only(t, api, "PUT /channels/"+to+"/messages/9/reactions/👀/@me")
		}
	})

	t.Run("without a destination", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error { return b.Ack(t.Context(), talk.Place{}, "9") })
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, ackCard, func(ctx context.Context, c assistant.Chat) error { return c.Ack(ctx, talk.OwnerDM, "card") })
	})

	t.Run("says what was refused", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.refused = map[string]bool{"PUT /channels/500/messages/9/reactions/👀/@me": true}
		if err := b.Ack(t.Context(), talk.Channel("500"), "9"); err == nil || !strings.HasPrefix(err.Error(), "add reaction: ") {
			t.Errorf("err=%v", err)
		}
	})
}

func TestBot_ShowTyping(t *testing.T) {
	t.Parallel()
	t.Run("DM and channel", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		for place, to := range map[talk.Place]string{talk.OwnerDM: "dm", talk.Channel("500"): "500"} {
			if err := b.ShowTyping(t.Context(), place); err != nil {
				t.Error(err)
			}
			only(t, api, "POST /channels/"+to+"/typing")
		}
	})

	t.Run("without a destination", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error { return b.ShowTyping(t.Context(), talk.Place{}) })
	})

	t.Run("says what was refused", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.refused = map[string]bool{"POST /channels/500/typing": true}
		if err := b.ShowTyping(t.Context(), talk.Channel("500")); err == nil || !strings.HasPrefix(err.Error(), "show typing: ") {
			t.Errorf("err=%v", err)
		}
	})
}

func TestBot_UpdateQuestion(t *testing.T) {
	t.Parallel()
	t.Run("without its channel", func(t *testing.T) {
		t.Parallel()
		missingDest(t, func(b *Bot) error {
			return b.UpdateQuestion(t.Context(), lostQuestion)
		})
	})

	t.Run("reports errors", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.refused[editBoard] = true
		if err := b.UpdateQuestion(t.Context(), store.Question{MessageID: "board", Text: "q"}); err == nil || !strings.Contains(err.Error(), "edit question") {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, "PATCH "+boardCard, func(ctx context.Context, c assistant.Chat) error {
			return c.UpdateQuestion(ctx, store.Question{MessageID: "card"})
		})
	})
}

func TestBot_Before(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	if _, err := b.Before(t.Context(), "500", "900", 2); err == nil || !strings.Contains(err.Error(), "channel 500") {
		t.Errorf("err=%v", err)
	}
	api.replies["GET /channels/500"] = coreChannel
	if _, err := b.Before(t.Context(), "500", "900", 2); err == nil || !strings.Contains(err.Error(), "messages in 500") {
		t.Errorf("err=%v", err)
	}
	api.replies["GET /channels/500/messages"] = messagesJSON("890", "880", "870")
	for limit, query := range map[int]string{2: "before=900&limit=8", 30: "before=900&limit=100"} {
		api.take()
		evs, err := b.Before(t.Context(), "500", "900", limit)
		if err != nil || len(evs) != min(limit, 3) || evs[len(evs)-1].ID != "890" {
			t.Errorf("evs=%+v err=%v", evs, err)
		}
		if calls := api.take(); calls[1].query != query {
			t.Errorf("query=%q", calls[1].query)
		}
	}
}

func TestBot_lastRead(t *testing.T) {
	t.Parallel()
	st := discordgo.NewState()
	st.User = &discordgo.User{ID: "bot"}
	b := &Bot{cfg: config.Discord{IgnoreAuthors: []string{"notifier"}}, s: &discordgo.Session{State: st}}
	var evs []store.Event
	for _, author := range []string{"alice", "bob", "notifier", "bot", "carol", "notifier"} {
		evs = append(evs, store.Event{AuthorID: author})
	}
	var got []string
	for _, ev := range b.lastRead(evs, 2) {
		got = append(got, ev.AuthorID)
	}
	if !slices.Equal(got, []string{"bob", "carol"}) {
		t.Errorf("got %v", got)
	}
}
