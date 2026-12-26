package discord

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
)

type permissionAsker struct {
	s   *discordgo.Session
	log *slog.Logger

	mu      sync.Mutex
	waiting map[string]chan permission.Decision
}

func newPermissionAsker(s *discordgo.Session, log *slog.Logger) *permissionAsker {
	return &permissionAsker{s: s, log: log, waiting: map[string]chan permission.Decision{}}
}

func (b *Bot) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	return b.permissions.ask(ctx, b.dm, req)
}

func (p *permissionAsker) ask(ctx context.Context, dm string, req permission.Request) (permission.Decision, error) {
	key := strconv.FormatInt(time.Now().UnixNano(), 36)
	answer := make(chan permission.Decision, 1)
	p.mu.Lock()
	p.waiting[key] = answer
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiting, key)
		p.mu.Unlock()
	}()
	embed, files := permissionMessage(req)
	msg, err := p.s.ChannelMessageSendComplex(dm, &discordgo.MessageSend{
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
	if _, err := p.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msg.ID, Channel: dm, Embeds: &embeds, Components: &comps}); err != nil {
		p.log.Warn("edit permission request", "err", err)
	}
	return d, nil
}

func (b *Bot) WaitingPermissions() int {
	b.permissions.mu.Lock()
	defer b.permissions.mu.Unlock()
	return len(b.permissions.waiting)
}

func (p *permissionAsker) answer(key string, allow bool) bool {
	p.mu.Lock()
	answer, ok := p.waiting[key]
	p.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case answer <- permission.Decision{Allow: allow}:
	default:
	}
	return true
}
