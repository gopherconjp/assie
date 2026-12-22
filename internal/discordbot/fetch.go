package discordbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"

	"github.com/gopherconjp/discord-agent/internal/agent"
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

func (b *Bot) ServeFetch(ctx context.Context, socket string) error {
	_ = os.Remove(socket)
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("listen %s: %w", socket, err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = ln.Close()
		return fmt.Errorf("chmod %s: %w", socket, err)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}
		go func() {
			defer func() { _ = conn.Close() }()
			var req fetchRequest
			if err := json.NewDecoder(conn).Decode(&req); err != nil {
				b.log.Warn("fetch request", "err", err)
				return
			}
			var res fetchResponse
			if out, err := b.fetch(req.Target, req.Limit); err != nil {
				res.Error = err.Error()
			} else {
				res.Output = out
			}
			if err := json.NewEncoder(conn).Encode(res); err != nil {
				b.log.Warn("fetch response", "err", err)
			}
		}()
	}
}

func Fetch(ctx context.Context, socket, target string, limit int, w io.Writer) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("常駐プロセスにつなげません（%s）: %w", socket, err)
	}
	defer func() { _ = conn.Close() }()
	if err := json.NewEncoder(conn).Encode(fetchRequest{Target: target, Limit: limit}); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	var res fetchResponse
	if err := json.NewDecoder(conn).Decode(&res); err != nil {
		return fmt.Errorf("receive: %w", err)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	_, err = fmt.Fprintln(w, res.Output)
	return err
}
