package discordbot

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
)

const keepMarks = 1000

type marks struct {
	mu  sync.Mutex
	ids []string
}

func (k *marks) add(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.ids = append(k.ids, id)
	k.ids = k.ids[max(0, len(k.ids)-keepMarks):]
}

func (k *marks) has(id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Contains(k.ids, id)
}

func (b *Bot) asksAsMember(m *discordgo.Message) bool {
	if !slices.Contains(b.cfg.MemberIDs, m.Author.ID) || m.Author.Bot || m.WebhookID != "" || !b.mentioned(m) || b.ignored(m.Author.ID) {
		return false
	}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		b.log.Warn("channel", "err", err)
		return false
	}
	return b.watched(ch)
}

func (b *Bot) answerMember(ctx context.Context, m *discordgo.Message) {
	if b.asksAsMember(m) && b.owner.Take(m.ID) {
		b.asked.add(m.ID)
		b.converse(ctx, b.memberMsg(ctx, m))
	}
}

func (b *Bot) memberMsg(ctx context.Context, m *discordgo.Message) agent.Msg {
	msg := b.mentionMsg(m)
	msg.Dest, msg.From = agent.MemberDest(m.ChannelID, m.Author.ID), displayName(m)
	if ch, err := b.channel(m.ChannelID); err == nil && b.visibleTo(ctx, m.Author.ID, ch) {
		msg.Recent = b.recent(ctx, m)
	}
	return msg
}

func (b *Bot) visibleTo(ctx context.Context, userID string, ch *discordgo.Channel) bool {
	if ch.Type == discordgo.ChannelTypeGuildPrivateThread {
		if _, err := b.s.ThreadMember(ch.ID, userID, false, discordgo.WithContext(ctx)); err != nil {
			return false
		}
	}
	perms, err := b.permissionsOf(ctx, userID, cmp.Or(parentID(ch), ch.ID))
	if err != nil {
		b.log.Warn("member permissions", "channel", ch.ID, "err", err)
		return false
	}
	needed := int64(discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory)
	if ch.Type == discordgo.ChannelTypeGuildVoice || ch.Type == discordgo.ChannelTypeGuildStageVoice {
		needed |= discordgo.PermissionVoiceConnect
	}
	return perms&needed == needed
}

func (b *Bot) permissionsOf(ctx context.Context, userID, channelID string) (int64, error) {
	guild, err := b.s.Guild(b.cfg.GuildID, discordgo.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	ch, err := b.s.Channel(channelID, discordgo.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	m, err := b.s.GuildMember(b.cfg.GuildID, userID, discordgo.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	ch.GuildID = b.cfg.GuildID
	now := discordgo.NewState()
	if err := now.GuildAdd(&discordgo.Guild{ID: b.cfg.GuildID, OwnerID: guild.OwnerID, Roles: guild.Roles, Channels: []*discordgo.Channel{ch}, Members: []*discordgo.Member{m}}); err != nil {
		return 0, err
	}
	return now.UserChannelPermissions(userID, channelID)
}
