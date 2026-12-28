package discord

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
)

type pendingPermission struct {
	answer chan permission.Decision
	member string
}

func (b *Bot) mayAnswer(userID string, p pendingPermission) bool {
	return userID == b.cfg.OwnerID || p.member != "" && userID == p.member && b.owner.IsMember(userID)
}

type permissionAsker struct {
	s   *discordgo.Session
	log *slog.Logger

	mu      sync.Mutex
	waiting map[string]pendingPermission
}

func newPermissionAsker(s *discordgo.Session, log *slog.Logger) *permissionAsker {
	return &permissionAsker{s: s, log: log, waiting: map[string]pendingPermission{}}
}

func (b *Bot) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	to, requestID := b.owner.PermissionPlace(req.Turn, req.ToolName, req.Input)
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return permission.Decision{}, err
	}
	return b.permissions.ask(ctx, channelID, requestID, to.Member(), req)
}

func (p *permissionAsker) ask(ctx context.Context, channelID, requestID, member string, req permission.Request) (permission.Decision, error) {
	key := rand.Text()
	answer := make(chan permission.Decision, 1)
	p.mu.Lock()
	p.waiting[key] = pendingPermission{answer, member}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiting, key)
		p.mu.Unlock()
	}()
	embed, files := permissionMessage(req)
	msg, err := p.s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Reference:       reference(channelID, requestID),
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      permissionComponents(key),
		Files:           files,
		AllowedMentions: &discordgo.MessageAllowedMentions{Parse: noMentions.Parse, RepliedUser: member != ""},
	})
	if err != nil {
		return permission.Decision{}, fmt.Errorf("post permission request: %w", err)
	}
	who := "オーナー"
	if member != "" {
		who = "依頼した人かオーナー"
	}
	var d permission.Decision
	select {
	case d = <-answer:
		if !d.Allow {
			d.Message = who + "が許可しませんでした"
		}
	case <-ctx.Done():
		d = permission.Decision{Message: "時間内に" + who + "の答えがありませんでした"}
	}
	embed.Footer = &discordgo.MessageEmbedFooter{Text: permissionResult(d, ctx.Err() != nil)}
	embeds := []*discordgo.MessageEmbed{embed}
	comps := []discordgo.MessageComponent{}
	if _, err := p.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msg.ID, Channel: channelID, Embeds: &embeds, Components: &comps}); err != nil {
		p.log.Warn("edit permission request", "err", err)
	}
	return d, nil
}

func (b *Bot) WaitingPermissions() int {
	b.permissions.mu.Lock()
	defer b.permissions.mu.Unlock()
	n := 0
	for _, pending := range b.permissions.waiting {
		if pending.member == "" {
			n++
		}
	}
	return n
}

func (p *permissionAsker) find(key string) (pendingPermission, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pending, ok := p.waiting[key]
	return pending, ok
}

func (p pendingPermission) settle(allow bool) {
	select {
	case p.answer <- permission.Decision{Allow: allow}:
	default:
	}
}
