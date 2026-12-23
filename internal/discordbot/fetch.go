package discordbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/socket"
)

var (
	linkRE = regexp.MustCompile(`/channels/(\d+|@me)/(\d+)(?:/(\d+))?`)
	idRE   = regexp.MustCompile(`^\d+$`)
)

func parseTarget(target string) (channelID, messageID string, err error) {
	if m := linkRE.FindStringSubmatch(target); m != nil {
		return m[2], m[3], nil
	}
	if idRE.MatchString(target) {
		return target, "", nil
	}
	return "", "", fmt.Errorf("発言のリンクかチャンネル ID を渡してください: %q", target)
}

type fetchRequest struct {
	Target string `json:"target"`
	Limit  int    `json:"limit"`
}

func (b *Bot) fetch(target string, limit int) (string, error) {
	channelID, around, err := parseTarget(target)
	if err != nil {
		return "", err
	}
	ch, err := b.channel(channelID)
	if err != nil {
		return "", fmt.Errorf("channel %s: %w", channelID, err)
	}
	if ch.GuildID != b.cfg.GuildID || !b.watched(ch) {
		return "", errors.New("見張る対象のチャンネルではないので読めません")
	}
	evs, err := b.messages(b.ctx, ch, min(max(limit, 1), 100), "", around)
	if err != nil {
		return "", err
	}
	return agent.FormatEvents(evs), nil
}

func (b *Bot) ServeFetch(ctx context.Context, path string) error {
	return socket.ServeText(ctx, path, func(_ context.Context, req fetchRequest) (string, error) {
		return b.fetch(req.Target, req.Limit)
	}, b.log)
}

func Fetch(ctx context.Context, path, target string, limit int, w io.Writer) error {
	return socket.CallText(ctx, path, fetchRequest{Target: target, Limit: limit}, w)
}
