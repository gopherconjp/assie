package discordbot

import (
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

func guestCall(id, user string) *discordgo.Message {
	return calling(message(id, "500", user))
}

func TestAnyoneWhoMentionsIsAnsweredByDefault(t *testing.T) {
	const ack = "PUT /channels/500/messages/510/reactions/👀/@me"
	change := func(fn func(*discordgo.Message)) *discordgo.Message {
		m := guestCall("510", "99")
		fn(m)
		return m
	}
	for _, c := range []struct {
		name     string
		m        *discordgo.Message
		off      bool
		ignored  []string
		channels []string
		answered bool
	}{
		{name: "someone unknown", m: guestCall("510", "99"), answered: true},
		{name: "turned off", m: guestCall("510", "99"), off: true},
		{name: "without a mention", m: message("510", "500", "99")},
		{name: "bot", m: change(func(m *discordgo.Message) { m.Author.Bot = true })},
		{name: "webhook", m: change(func(m *discordgo.Message) { m.WebhookID = "99" })},
		{name: "ignored author", m: guestCall("510", "99"), ignored: []string{"99"}},
		{name: "channel not watched", m: guestCall("510", "99"), channels: []string{"501"}},
	} {
		b, api, _ := newBot(t)
		api.replies["GET /channels/500"] = coreChannel
		b.cfg.IgnoreAuthors, b.cfg.Channels = c.ignored, c.channels
		if c.off {
			b.cfg.Guests.Answer = new(false)
		}
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: c.m})
		if got := slices.Contains(routes(api.take()), ack); got != c.answered {
			t.Errorf("%s: answered=%v", c.name, got)
		}
		if len(b.ingest) != 1 {
			t.Errorf("%s: must also be read as a notification", c.name)
		}
		b.cfg.IgnoreAuthors, b.cfg.Channels = nil, nil
		if ev, ok := b.event(c.m, &discordgo.Channel{ID: "500", GuildID: "g"}, ""); !ok || ev.Asked != c.answered || ev.Guest != c.answered {
			t.Errorf("%s: event=%+v", c.name, ev)
		}
	}
}

func TestListedMemberIsNotAGuest(t *testing.T) {
	b, api, _ := newBot(t)
	api.replies["GET /channels/500"] = coreChannel
	b.cfg.MemberIDs = []string{"21"}
	m := guestCall("510", "21")
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
	if ev, _ := b.event(m, &discordgo.Channel{ID: "500", GuildID: "g"}, ""); !ev.Asked || ev.Guest {
		t.Errorf("event=%+v", ev)
	}
}

func TestGuestOverTheLimitIsToldOnceAndLeftToTheReaders(t *testing.T) {
	b, api, _ := newBot(t)
	api.replies["GET /channels/500"] = coreChannel
	var answered, told []string
	for _, id := range []string{"510", "511", "512", "513"} {
		m := guestCall(id, "99")
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		calls := api.take()
		if slices.Contains(routes(calls), "PUT /channels/500/messages/"+id+"/reactions/👀/@me") {
			answered = append(answered, id)
		}
		if called(calls, "POST /channels/500/messages", "依頼が多く", `"message_id":"`+id+`"`) {
			told = append(told, id)
		}
		if ev, _ := b.event(m, &discordgo.Channel{ID: "500", GuildID: "g"}, ""); ev.Asked != slices.Contains(answered, id) {
			t.Errorf("%s: an unanswered mention must stay an ordinary notification: %+v", id, ev)
		}
	}
	if !slices.Equal(answered, []string{"510", "511"}) || !slices.Equal(told, []string{"512"}) || len(b.ingest) != 4 {
		t.Errorf("answered=%q told=%q ingest=%d", answered, told, len(b.ingest))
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

func TestGuestIsAnsweredForTheBotsRoleButNotASharedOne(t *testing.T) {
	b, api, _ := newBot(t)
	api.replies["GET /channels/500"] = coreChannel
	api.replies["GET /guilds/g/members/bot"] = `{"roles":["staff","own"]}`
	api.replies["GET /guilds/g/roles"] = `[{"id":"staff"},{"id":"own","tags":{"bot_id":"application"}}]`
	b.learnRoles(&discordgo.Ready{User: &discordgo.User{ID: "bot"}})
	api.take()
	for id, c := range map[string]struct {
		role     string
		answered bool
	}{"510": {"own", true}, "511": {"staff", false}} {
		m := message(id, "500", "99")
		m.MentionRoles = []string{c.role}
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		if got := slices.Contains(routes(api.take()), "PUT /channels/500/messages/"+id+"/reactions/👀/@me"); got != c.answered {
			t.Errorf("%s: answered=%v", c.role, got)
		}
	}
}
