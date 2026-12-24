package discordbot

import (
	"cmp"
	"context"
	"slices"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

type requester int

const (
	notRequesting requester = iota
	listedMember
	guest
)

func (b *Bot) requester(m *discordgo.Message) requester {
	if m.Author.Bot || m.WebhookID != "" || !b.mentioned(m) || b.ignored(m.Author.ID) {
		return notRequesting
	}
	who := guest
	if slices.Contains(b.cfg.MemberIDs, m.Author.ID) {
		who = listedMember
	} else if !b.cfg.Guests.Answered() {
		return notRequesting
	}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		b.log.Warn("channel", "err", err)
		return notRequesting
	}
	if !b.watched(ch) {
		return notRequesting
	}
	return who
}

func (b *Bot) answerMember(ctx context.Context, m *discordgo.Message) {
	who := b.requester(m)
	if who == notRequesting || !b.owner.Take(m.ID) {
		return
	}
	msg := b.memberMsg(m)
	if who == guest {
		msg.Dest = agent.GuestDest(m.ChannelID, m.Author.ID)
		if !b.owner.AdmitGuest(ctx, msg) {
			return
		}
	}
	b.asked.Store(m.ID, who)
	msg.Recent = b.recentFor(ctx, m)
	b.converse(ctx, msg)
}

func (b *Bot) memberMsg(m *discordgo.Message) agent.Msg {
	msg := b.mentionMsg(m)
	msg.Dest, msg.From = agent.MemberDest(m.ChannelID, m.Author.ID), displayName(m)
	return msg
}

func (b *Bot) recentFor(ctx context.Context, m *discordgo.Message) []store.Event {
	if ch, err := b.channel(m.ChannelID); err != nil || !b.visibleTo(ctx, m.Author.ID, ch) {
		return nil
	}
	return b.recent(ctx, m)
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
