package discordbot

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/config"
)

var (
	linkRE = regexp.MustCompile(`/channels/(\d+|@me)/(\d+)(?:/(\d+))?`)
	idRE   = regexp.MustCompile(`^\d+$`)
)

// parseTarget は発言のリンクかチャンネル ID から、チャンネルと（リンクなら）発言の ID を取り出す。
func parseTarget(target string) (channelID, messageID string, err error) {
	if m := linkRE.FindStringSubmatch(target); m != nil {
		return m[2], m[3], nil
	}
	if idRE.MatchString(target) {
		return target, "", nil
	}
	return "", "", fmt.Errorf("発言のリンクかチャンネル ID を渡してください: %q", target)
}

// Fetch は target（発言のリンクならその前後、チャンネル ID なら新しい側）の発言を limit 件まで読み、
// 本体に渡すのと同じ外部データの形で w に書く。読むのは見張る対象のチャンネルだけ。gateway には接続しない。
func Fetch(cfg config.Discord, token, target string, limit int, w io.Writer) error {
	channelID, around, err := parseTarget(target)
	if err != nil {
		return err
	}
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return fmt.Errorf("discord session: %w", err)
	}
	b := &Bot{cfg: cfg, s: s, log: slog.New(slog.DiscardHandler)}
	ch, err := s.Channel(channelID)
	if err != nil {
		return fmt.Errorf("channel %s: %w", channelID, err)
	}
	if ch.GuildID != cfg.GuildID || !b.watched(ch) {
		return errors.New("見張る対象のチャンネルではないので読めません")
	}
	msgs, err := s.ChannelMessages(ch.ID, min(max(limit, 1), 100), "", "", around)
	if err != nil {
		return fmt.Errorf("messages: %w", err)
	}
	parent := ""
	if p := parentID(ch); p != "" {
		if pc, err := s.Channel(p); err == nil {
			parent = pc.Name
		}
	}
	_, err = fmt.Fprintln(w, agent.FormatEvents(b.events(msgs, ch, parent)))
	return err
}
