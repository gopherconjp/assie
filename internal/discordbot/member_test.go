package discordbot

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

func calling(m *discordgo.Message) *discordgo.Message {
	m.Mentions = []*discordgo.User{{ID: "bot"}}
	return m
}

func TestOnlyChosenMembersAreAnswered(t *testing.T) {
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
	}{
		{"chosen", []string{"20", "21"}, calling(message("510", "500", "21")), true},
		{"nobody chosen", nil, calling(message("510", "500", "21")), false},
		{"someone else", []string{"21"}, calling(message("510", "500", "22")), false},
		{"same name", []string{"21"}, from(func(m *discordgo.Message) { m.Author = &discordgo.User{ID: "22", Username: "21"} }), false},
		{"without a mention", []string{"21"}, message("510", "500", "21"), false},
		{"bot", []string{"21"}, from(func(m *discordgo.Message) { m.Author.Bot = true }), false},
		{"webhook", []string{"21"}, from(func(m *discordgo.Message) { m.WebhookID = "21" }), false},
	} {
		b, api, _ := newBot(t)
		b.cfg.MemberIDs = c.members
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: c.m})
		if got := slices.Contains(routes(api.take()), "PUT /channels/500/messages/510/reactions/👀/@me"); got != c.answered {
			t.Errorf("%s: answered=%v", c.name, got)
		}
		if len(b.ingest) != 1 || <-b.ingest != c.m {
			t.Errorf("%s: must also be read as a notification", c.name)
		}
		ch := &discordgo.Channel{ID: "500", GuildID: "g"}
		if ev, ok := b.event(c.m, ch, ""); !ok || ev.Asked != c.answered {
			t.Errorf("%s: event=%+v", c.name, ev)
		}
	}
	for _, guild := range []string{"", "other"} {
		b, api, _ := newBot(t)
		b.cfg.MemberIDs = []string{"21"}
		b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: from(func(m *discordgo.Message) { m.GuildID = guild })})
		if calls := api.take(); len(calls) != 0 || len(b.ingest) != 0 {
			t.Errorf("guild %q: calls=%q", guild, calls)
		}
	}
}

func TestMemberCommandIsAnsweredInTheChannel(t *testing.T) {
	b, api, _ := newBot(t)
	b.cfg.MemberIDs = []string{"21"}
	b.onMessage(t.Context(), b.s, &discordgo.MessageCreate{Message: calling(with(message("510", "500", "21"), "<@bot> !board"))})
	calls := api.take()
	if !called(calls, "POST /channels/500/messages", "オーナーだけ", `"message_id":"510"`) || called(calls, postDM) {
		t.Errorf("calls=%q", calls)
	}
}

func TestMemberMsgNamesWhoAsked(t *testing.T) {
	b, _, _ := newBot(t)
	m := calling(with(message("510", "500", "21"), "<@bot> 調べて"))
	m.Member = &discordgo.Member{Nick: "alice"}
	got := b.memberMsg(t.Context(), m)
	if got.Dest != agent.MemberDest("500", "21") || got.From != "alice" || got.Text != "調べて" || got.ID != "510" {
		t.Errorf("msg=%+v", got)
	}
}

func TestBackfillKeepsTheMarkOfAnAnsweredMention(t *testing.T) {
	b, api, st := newBot(t)
	b.cfg.MemberIDs = []string{"21"}
	if err := b.inbox.SetCursor("500", "400"); err != nil {
		t.Fatal(err)
	}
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
}

type memberTurn struct {
	OwnerActions
	who string
}

func (m memberTurn) Requester(turn string) string {
	if turn == "member" {
		return m.who
	}
	return ""
}

func TestMemberFetchesOnlyWhatTheyCanSee(t *testing.T) {
	const view, history = discordgo.PermissionViewChannel, discordgo.PermissionReadMessageHistory
	b, api, _ := newBot(t)
	b.owner = memberTurn{b.owner, "21"}
	api.replies["GET /guilds/g"] = fmt.Sprintf(`{"id":"g","owner_id":"1","roles":[{"id":"g","permissions":"%d"},{"id":"staff","permissions":"0"}]}`, view|history)
	api.replies["GET /guilds/g/members/21"] = `{"user":{"id":"21"},"roles":[]}`
	hidden := func(deny int64) string {
		return fmt.Sprintf(`"permission_overwrites":[{"id":"g","type":0,"deny":"%d","allow":"0"},{"id":"staff","type":0,"deny":"0","allow":"%d"}]`, deny, deny)
	}
	for id, ch := range map[string]string{
		"500": `{"id":"500","guild_id":"g","type":0}`,
		"501": `{"id":"501","guild_id":"g","type":0,` + hidden(view) + `}`,
		"502": `{"id":"502","guild_id":"g","type":0,` + hidden(history) + `}`,
		"600": `{"id":"600","guild_id":"g","type":11,"parent_id":"500"}`,
		"601": `{"id":"601","guild_id":"g","type":11,"parent_id":"501"}`,
		"602": `{"id":"602","guild_id":"g","type":12,"parent_id":"500"}`,
		"603": `{"id":"603","guild_id":"g","type":12,"parent_id":"500"}`,
	} {
		api.replies["GET /channels/"+id] = ch
		api.replies["GET /channels/"+id+"/messages"] = messagesJSON("890")
	}
	api.replies["GET /channels/603/thread-members/21"] = `{"user_id":"21"}`
	check := func(turn string, want map[string]bool) {
		t.Helper()
		for id, ok := range want {
			out, err := b.fetch(t.Context(), fetchRequest{Target: id, Limit: 5, Turn: turn})
			if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "依頼した人") || out != "") {
				t.Errorf("%q in %s: out=%q err=%v", turn, id, out, err)
			}
		}
	}
	check("member", map[string]bool{"500": true, "501": false, "502": false, "600": true, "601": false, "602": false, "603": true})
	check("owner", map[string]bool{"500": true, "501": true, "601": true, "602": true})

	if err := b.s.State.GuildAdd(&discordgo.Guild{
		ID: "g", OwnerID: "1", Members: []*discordgo.Member{{GuildID: "g", User: &discordgo.User{ID: "21"}, Roles: []string{"staff"}}},
		Roles:    []*discordgo.Role{{ID: "g", Permissions: view | history}, {ID: "staff"}},
		Channels: []*discordgo.Channel{{ID: "501", GuildID: "g", PermissionOverwrites: []*discordgo.PermissionOverwrite{{ID: "g", Deny: view}, {ID: "staff", Allow: view}}}},
	}); err != nil {
		t.Fatal(err)
	}
	check("member", map[string]bool{"501": false})
	delete(api.replies, "GET /guilds/g/members/21")
	check("member", map[string]bool{"500": false})
}

func TestAskedMarkIsShownInFetchedMessages(t *testing.T) {
	if got := agent.FormatEvents([]store.Event{{ID: "1", Asked: true}}); !strings.Contains(got, `"asked_bot": true`) {
		t.Errorf("events=%s", got)
	}
}
