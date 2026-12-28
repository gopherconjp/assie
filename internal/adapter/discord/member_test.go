package discord

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func calling(m *discordgo.Message) *discordgo.Message {
	m.Mentions = []*discordgo.User{{ID: "bot"}}
	return m
}

func chooseMembers(t *testing.T, st *store.Store, ids ...string) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool {
		s.MemberChanges = map[string]bool{"21": false, "22": false}
		for _, id := range ids {
			s.MemberChanges[id] = true
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBot_requester(t *testing.T) {
	t.Parallel()
	t.Run("only chosen members are answered", func(t *testing.T) {
		t.Parallel()
		from := func(change func(*discordgo.Message)) *discordgo.Message {
			m := calling(message("510", "500", "21"))
			change(m)
			return m
		}
		for _, c := range []struct {
			name     string
			members  []string
			m        *discordgo.Message
			answered bool

			ignoreChannels, ignoreAuthors []string
		}{
			{"chosen", []string{"20", "21"}, calling(message("510", "500", "21")), true, nil, nil},
			{"nobody chosen", nil, calling(message("510", "500", "21")), false, nil, nil},
			{"someone else", []string{"21"}, calling(message("510", "500", "22")), false, nil, nil},
			{"same name", []string{"21"}, from(func(m *discordgo.Message) { m.Author = &discordgo.User{ID: "22", Username: "21"} }), false, nil, nil},
			{"without a mention", []string{"21"}, message("510", "500", "21"), false, nil, nil},
			{"bot", []string{"21"}, from(func(m *discordgo.Message) { m.Author.Bot = true }), false, nil, nil},
			{"webhook", []string{"21"}, from(func(m *discordgo.Message) { m.WebhookID = "21" }), false, nil, nil},
			{"ignored channel", []string{"21"}, calling(message("510", "500", "21")), false, []string{"500"}, nil},
			{"ignored author", []string{"21"}, calling(message("510", "500", "21")), false, nil, []string{"21"}},
		} {
			b, api, st := newBot(t)
			chooseMembers(t, st, c.members...)
			api.replies["GET /channels/500"] = coreChannel
			b.cfg.Guests.Answer = new(false)
			b.cfg.IgnoreChannels, b.cfg.IgnoreAuthors = c.ignoreChannels, c.ignoreAuthors
			b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: c.m})
			if got := slices.Contains(routes(api.take()), "PUT /channels/500/messages/510/reactions/👀/@me"); got != c.answered {
				t.Errorf("%s: answered=%v", c.name, got)
			}
			if len(b.ingest.queue) != 1 || <-b.ingest.queue != (arrived{c.m}) {
				t.Errorf("%s: must also be read as a notification", c.name)
			}
			b.cfg.IgnoreChannels, b.cfg.IgnoreAuthors = nil, nil
			ch := &discordgo.Channel{ID: "500", GuildID: "g"}
			if ev, ok := b.event(c.m, ch, ""); !ok || ev.Asked != c.answered {
				t.Errorf("%s: event=%+v", c.name, ev)
			}
		}
		for _, guild := range []string{"", "other"} {
			b, api, _ := newBot(t)
			b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: from(func(m *discordgo.Message) { m.GuildID = guild })})
			if calls := api.take(); len(calls) != 0 || len(b.ingest.queue) != 0 {
				t.Errorf("guild %q: calls=%q", guild, calls)
			}
		}
	})

	t.Run("anyone who mentions is answered by default", func(t *testing.T) {
		t.Parallel()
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
			if len(b.ingest.queue) != 1 {
				t.Errorf("%s: must also be read as a notification", c.name)
			}
			b.cfg.IgnoreAuthors, b.cfg.Channels = nil, nil
			if ev, ok := b.event(c.m, &discordgo.Channel{ID: "500", GuildID: "g"}, ""); !ok || ev.Asked != c.answered || ev.Guest != c.answered {
				t.Errorf("%s: event=%+v", c.name, ev)
			}
		}
	})

	t.Run("a change takes effect on the next mention", func(t *testing.T) {
		t.Parallel()
		b, api, st := newBot(t)
		api.replies["GET /channels/500"] = coreChannel
		for _, members := range [][]string{{"99"}, nil, {"21", "99"}} {
			chooseMembers(t, st, members...)
			for _, user := range []string{"21", "99"} {
				want := guest
				if slices.Contains(members, user) {
					want = listedMember
				}
				if got := b.requester(guestCall("510", user)); got != want {
					t.Errorf("members=%q %s: %v", members, user, got)
				}
			}
		}
	})

	t.Run("listed member is not a guest", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.replies["GET /channels/500"] = coreChannel
		m := guestCall("510", "21")
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: m})
		if ev, _ := b.event(m, &discordgo.Channel{ID: "500", GuildID: "g"}, ""); !ev.Asked || ev.Guest {
			t.Errorf("event=%+v", ev)
		}
	})
}

func TestBot_answerMember(t *testing.T) {
	t.Parallel()
	t.Run("member command is answered in the channel", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.replies["GET /channels/500"] = coreChannel
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: calling(with(message("510", "500", "21"), "<@bot> !board"))})
		calls := api.take()
		if !called(calls, "POST /channels/500/messages", "オーナーだけ", `"message_id":"510"`) || called(calls, postDM) {
			t.Errorf("calls=%q", calls)
		}
	})

	t.Run("guest over the limit is told once and left to the readers", func(t *testing.T) {
		t.Parallel()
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
		if !slices.Equal(answered, []string{"510", "511"}) || !slices.Equal(told, []string{"512"}) || len(b.ingest.queue) != 4 {
			t.Errorf("answered=%q told=%q ingest=%d", answered, told, len(b.ingest.queue))
		}
	})
}

func TestBot_memberMsg(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	m := calling(with(message("510", "500", "21"), "<@bot> 調べて"))
	m.Member = &discordgo.Member{Nick: "alice"}
	got := b.memberMsg(m)
	if got.Place != talk.Member("500", "21") || got.From != "alice" || got.Text != "調べて" || got.ID != "510" {
		t.Errorf("msg=%+v", got)
	}
}

func Test_marks_who(t *testing.T) {
	t.Parallel()
	t.Run("old marks are forgotten", func(t *testing.T) {
		t.Parallel()
		var k marks
		k.add("0", listedMember)
		k.add("1", guest)
		for i := range keepMarks - 1 {
			k.add(strconv.Itoa(i+2), listedMember)
		}
		for id, want := range map[string]requester{"0": notRequesting, "1": guest, strconv.Itoa(keepMarks): listedMember} {
			if got := k.who(id); got != want {
				t.Errorf("%s: %v, want %v", id, got, want)
			}
		}
		if len(k.kept) != keepMarks {
			t.Errorf("kept %d marks", len(k.kept))
		}
	})

	t.Run("backfill keeps the mark of an answered mention", func(t *testing.T) {
		t.Parallel()
		b, api, st := newBot(t)
		if err := b.inbox.SetCursor("500", "400"); err != nil {
			t.Fatal(err)
		}
		api.replies["GET /channels/500"] = coreChannel
		api.replies["GET /guilds/g/channels"] = `[{"id":"500","name":"core","type":0,"last_message_id":"520"}]`
		api.replies["GET /guilds/g/threads/active"] = `{"threads":[]}`
		api.replies["GET /channels/500/messages"] = `[{"id":"520","channel_id":"500","content":"b","author":{"id":"21"}},{"id":"510","channel_id":"500","content":"a","author":{"id":"21"},"mentions":[{"id":"bot"}]}]`
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: calling(message("520", "500", "21"))})
		b.backfill()
		got := map[string]bool{}
		for _, ev := range inboxOf(st) {
			got[ev.ID] = ev.Asked
		}
		if len(got) != 2 || got["510"] || !got["520"] {
			t.Errorf("only the mention answered by this process is marked: %v", got)
		}
	})

	t.Run("mark stays after the mention is taken in", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, st := newMemberBot(t)
			b.openGate(t)
			b.receive(memberAsked(t))
			b.ingestAll()
			if got := inboxOf(st); len(got) != 1 || !got[0].Asked {
				t.Fatalf("inbox=%+v", got)
			}
			if got, err := b.Before(t.Context(), "500", "50", 5); err != nil || len(got) != 1 || !got[0].Asked {
				t.Errorf("before=%+v err=%v", got, err)
			}
		})
	})
}

type memberTurn struct {
	OwnerActions
	who string
}

func (m memberTurn) Requester(turn string) (string, bool) {
	if turn == "member" {
		return m.who, true
	}
	return "", turn != "ended"
}

const canReadCore = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory

func letRead(api *fakeDiscord, permissions int64) {
	api.replies["GET /guilds/g"] = fmt.Sprintf(`{"id":"g","owner_id":"1","roles":[{"id":"g","permissions":"%d"},{"id":"staff","permissions":"0"}]}`, permissions)
	api.replies["GET /guilds/g/members/21"] = `{"user":{"id":"21"},"roles":[]}`
}

func TestBot_visibleTo(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	b.owner = memberTurn{b.owner, "21"}
	letRead(api, canReadCore)
	hidden := func(deny int64) string {
		return fmt.Sprintf(`"permission_overwrites":[{"id":"g","type":0,"deny":"%d","allow":"0"},{"id":"staff","type":0,"deny":"0","allow":"%d"}]`, deny, deny)
	}
	connect := fmt.Sprintf(`"permission_overwrites":[{"id":"g","type":0,"deny":"0","allow":"%d"}]`, discordgo.PermissionVoiceConnect)
	for id, ch := range map[string]string{
		"500": `{"id":"500","guild_id":"g","type":0}`,
		"501": `{"id":"501","guild_id":"g","type":0,` + hidden(discordgo.PermissionViewChannel) + `}`,
		"502": `{"id":"502","guild_id":"g","type":0,` + hidden(discordgo.PermissionReadMessageHistory) + `}`,
		"600": `{"id":"600","guild_id":"g","type":11,"parent_id":"500"}`,
		"601": `{"id":"601","guild_id":"g","type":11,"parent_id":"501"}`,
		"602": `{"id":"602","guild_id":"g","type":12,"parent_id":"500"}`,
		"603": `{"id":"603","guild_id":"g","type":12,"parent_id":"500"}`,
		"700": `{"id":"700","guild_id":"g","type":2}`,
		"701": `{"id":"701","guild_id":"g","type":2,` + connect + `}`,
		"702": `{"id":"702","guild_id":"g","type":13}`,
	} {
		api.replies["GET /channels/"+id] = ch
		api.replies["GET /channels/"+id+"/messages"] = messagesJSON("890")
	}
	api.replies["GET /channels/603/thread-members/21"] = `{"user_id":"21"}`
	check := func(turn, refusal string, want map[string]bool) {
		t.Helper()
		for id, ok := range want {
			out, err := b.fetch(t.Context(), query.FetchRequest{Target: id, Limit: 5, Turn: turn})
			if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), refusal) || out != "") {
				t.Errorf("%q in %s: out=%q err=%v", turn, id, out, err)
			}
		}
	}
	check("member", "依頼した人", map[string]bool{"500": true, "501": false, "502": false, "600": true, "601": false, "602": false, "603": true, "700": false, "701": true, "702": false})
	for turn, shown := range map[string]bool{"member": false, "owner": true} {
		if out, err := b.fetch(t.Context(), query.FetchRequest{Target: "500", Limit: 5, Turn: turn}); err != nil || strings.Contains(out, "author_id") != shown {
			t.Errorf("only the owner's requests see user IDs: %s: %s err=%v", turn, out, err)
		}
	}
	check("owner", "", map[string]bool{"500": true, "501": true, "601": true, "602": true, "700": true})
	check("ended", "終わった作業", map[string]bool{"500": false})

	api.replies["GET /guilds/g/members/21"] = `{"user":{"id":"21"},"roles":["staff"]}`
	check("member", "", map[string]bool{"501": true})
	delete(api.replies, "GET /guilds/g/members/21")
	check("member", "依頼した人", map[string]bool{"500": false})
}

func TestBot_permissionsOf(t *testing.T) {
	t.Parallel()
	for route, want := range map[string]string{"GET /guilds/g": "get guild: ", "GET /channels/500": "get channel: ", "GET /guilds/g/members/21": "get member: "} {
		b, api, _ := newBot(t)
		letRead(api, canReadCore)
		api.replies["GET /channels/500"] = coreChannel
		if perms, err := b.permissionsOf(t.Context(), "21", "500"); err != nil || perms == 0 {
			t.Errorf("perms=%d err=%v", perms, err)
		}
		api.refused = map[string]bool{route: true}
		if perms, err := b.permissionsOf(t.Context(), "21", "500"); perms != 0 || err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: perms=%d err=%v", route, perms, err)
		}
	}
}

func TestBot_recentFor(t *testing.T) {
	t.Parallel()
	for permissions, want := range map[int64]int{canReadCore: 1, discordgo.PermissionViewChannel: 0} {
		b, api, _ := newBot(t)
		letRead(api, permissions)
		api.replies["GET /channels/500"] = coreChannel
		api.replies["GET /channels/500/messages"] = messagesJSON("890")
		if got := b.recentFor(t.Context(), calling(message("510", "500", "21"))); len(got) != want {
			t.Errorf("permissions=%d recent=%+v", permissions, got)
		}
	}
}

func guestCall(id, user string) *discordgo.Message {
	return calling(message(id, "500", user))
}
