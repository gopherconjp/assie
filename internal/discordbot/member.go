package discordbot

import (
	"cmp"
	"context"
	"slices"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
)

func (b *Bot) asksAsMember(m *discordgo.Message) bool {
	return slices.Contains(b.cfg.MemberIDs, m.Author.ID) && !m.Author.Bot && m.WebhookID == "" && b.mentioned(m)
}

func (b *Bot) memberMsg(ctx context.Context, m *discordgo.Message) agent.Msg {
	msg := b.channelMsg(ctx, m)
	msg.Dest, msg.From = agent.MemberDest(m.ChannelID, m.Author.ID), displayName(m)
	return msg
}

const canRead = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory

func (b *Bot) visibleTo(ctx context.Context, userID string, ch *discordgo.Channel) bool {
	if ch.Type == discordgo.ChannelTypeGuildPrivateThread {
		if _, err := b.s.ThreadMember(ch.ID, userID, false, discordgo.WithContext(ctx)); err != nil {
			return false
		}
	}
	m, err := b.s.GuildMember(b.cfg.GuildID, userID, discordgo.WithContext(ctx))
	if err != nil {
		return false
	}
	if err := b.s.State.MemberAdd(m); err != nil {
		b.log.Debug("remember member", "err", err)
	}
	perms, err := b.s.UserChannelPermissions(userID, cmp.Or(parentID(ch), ch.ID), discordgo.WithContext(ctx))
	return err == nil && perms&canRead == canRead
}
