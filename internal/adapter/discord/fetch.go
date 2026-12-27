package discord

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

var (
	linkRE = regexp.MustCompile(`/channels/(\d+|@me)/(\d+)(?:/(\d+))?`)
	idRE   = regexp.MustCompile(`^\d+$`)
)

const DefaultFetchLimit = 30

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
	Turn   string `json:"turn,omitempty"`
}

func (b *Bot) fetch(ctx context.Context, req fetchRequest) (string, error) {
	channelID, around, err := parseTarget(req.Target)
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
	who, running := b.owner.Requester(req.Turn)
	if !running && req.Turn != "" {
		return "", errors.New("終わった作業からは読めません")
	}
	if who != "" && !b.visibleTo(ctx, who, ch) {
		return "", errors.New("依頼した人が見られるか確かめられないチャンネルなので読めません")
	}
	evs, err := b.messages(ctx, ch, min(max(req.Limit, 1), 100), "", around)
	if err != nil {
		return "", err
	}
	if who == "" {
		return prompt.FormatEventsWithAuthorIDs(evs), nil
	}
	return prompt.FormatEvents(evs), nil
}

func (b *Bot) ServeFetch(ctx context.Context, l *socket.Listener) error {
	return socket.ServeText(ctx, l, b.fetch, b.log)
}

func Fetch(ctx context.Context, path, target string, limit int, w io.Writer) error {
	return socket.CallText(ctx, path, fetchRequest{Target: target, Limit: limit, Turn: os.Getenv(query.TurnEnv)}, w)
}
