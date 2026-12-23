package discordbot

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/permission"
)

func (b *Bot) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	key := strconv.FormatInt(time.Now().UnixNano(), 36)
	answer := make(chan permission.Decision, 1)
	b.permMu.Lock()
	b.perms[key] = answer
	b.permMu.Unlock()
	defer func() {
		b.permMu.Lock()
		delete(b.perms, key)
		b.permMu.Unlock()
	}()
	embed, files := permissionMessage(req)
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      permissionComponents(key),
		Files:           files,
		AllowedMentions: noMentions,
	})
	if err != nil {
		return permission.Decision{}, fmt.Errorf("post permission request: %w", err)
	}
	var d permission.Decision
	select {
	case d = <-answer:
	case <-ctx.Done():
		d = permission.Decision{Message: "時間内にオーナーの答えがありませんでした"}
	}
	embed.Footer = &discordgo.MessageEmbedFooter{Text: permissionResult(d, ctx.Err() != nil)}
	embeds := []*discordgo.MessageEmbed{embed}
	comps := []discordgo.MessageComponent{}
	if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msg.ID, Channel: b.dm, Embeds: &embeds, Components: &comps}); err != nil {
		b.log.Warn("edit permission request", "err", err)
	}
	return d, nil
}

func (b *Bot) answerPermission(key string, allow bool) bool {
	b.permMu.Lock()
	answer, ok := b.perms[key]
	b.permMu.Unlock()
	if !ok {
		return false
	}
	select {
	case answer <- permission.Decision{Allow: allow}:
	default:
	}
	return true
}
