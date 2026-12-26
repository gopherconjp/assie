package discord

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

type requester int

const (
	notRequesting requester = iota
	listedMember
	guest
)

const keepMarks = 1000

type mark struct {
	id  string
	who requester
}

type marks struct {
	mu   sync.Mutex
	kept []mark
}

func (k *marks) add(id string, who requester) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.kept = append(k.kept, mark{id, who})
	k.kept = k.kept[max(0, len(k.kept)-keepMarks):]
}

func (k *marks) who(id string) requester {
	k.mu.Lock()
	defer k.mu.Unlock()
	if i := slices.IndexFunc(k.kept, func(m mark) bool { return m.id == id }); i >= 0 {
		return k.kept[i].who
	}
	return notRequesting
}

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
		msg.Place = talk.Guest(m.ChannelID, m.Author.ID)
		if !b.owner.AdmitGuest(ctx, msg) {
			return
		}
	}
	b.asked.add(m.ID, who)
	msg.Recent = b.recentFor(ctx, m)
	b.converse(ctx, msg)
}

func (b *Bot) memberMsg(m *discordgo.Message) assistant.Msg {
	msg := b.mentionMsg(m)
	msg.Place, msg.From = talk.Member(m.ChannelID, m.Author.ID), displayName(m)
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
		return 0, fmt.Errorf("get guild: %w", err)
	}
	ch, err := b.s.Channel(channelID, discordgo.WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("get channel: %w", err)
	}
	m, err := b.s.GuildMember(b.cfg.GuildID, userID, discordgo.WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("get member: %w", err)
	}
	ch.GuildID = b.cfg.GuildID
	now := discordgo.NewState()
	if err := now.GuildAdd(&discordgo.Guild{ID: b.cfg.GuildID, OwnerID: guild.OwnerID, Roles: guild.Roles, Channels: []*discordgo.Channel{ch}, Members: []*discordgo.Member{m}}); err != nil {
		return 0, fmt.Errorf("add guild: %w", err)
	}
	perms, err := now.UserChannelPermissions(userID, channelID)
	if err != nil {
		return 0, fmt.Errorf("compute permissions: %w", err)
	}
	return perms, nil
}
