package discordbot

import (
	"slices"
	"testing"

	"github.com/bwmarrin/discordgo"
)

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
