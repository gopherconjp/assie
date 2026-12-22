package discordbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

type fetchResponse struct {
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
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
	msgs, err := b.s.ChannelMessages(ch.ID, min(max(limit, 1), 100), "", "", around)
	if err != nil {
		return "", fmt.Errorf("messages: %w", err)
	}
	return agent.FormatEvents(b.events(msgs, ch, b.parentName(ch))), nil
}

func (b *Bot) ServeFetch(ctx context.Context, path string) error {
	return socket.Serve(ctx, path, func(conn net.Conn) error {
		var req fetchRequest
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			return fmt.Errorf("decode: %w", err)
		}
		var res fetchResponse
		if out, err := b.fetch(req.Target, req.Limit); err != nil {
			res.Error = err.Error()
		} else {
			res.Output = out
		}
		return json.NewEncoder(conn).Encode(res)
	}, b.log)
}

func Fetch(ctx context.Context, path, target string, limit int, w io.Writer) error {
	res, err := socket.Call[fetchRequest, fetchResponse](ctx, path, fetchRequest{Target: target, Limit: limit})
	if err != nil {
		return fmt.Errorf("常駐プロセスに頼めません: %w", err)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	_, err = fmt.Fprintln(w, res.Output)
	return err
}
