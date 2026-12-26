package discord

import (
	"cmp"

	"github.com/bwmarrin/discordgo"
)

type backlog struct {
	unlisted bool
	unread   map[string]bool
	waiting  []*discordgo.Message
	from     string
}

func (l *backlog) startFrom(messageID string) { l.from = cmp.Or(l.from, messageID) }

func (l *backlog) since(lastSeen string) string { return cmp.Or(lastSeen, l.from) }

func (l *backlog) startOver(unlisted bool) {
	l.unlisted = unlisted
	clear(l.unread)
}

func (l *backlog) markUnread(channelID string) {
	if l.unread == nil {
		l.unread = map[string]bool{}
	}
	l.unread[channelID] = true
}

func (l *backlog) isBehind() bool { return l.unlisted || len(l.unread) > 0 }

func (l *backlog) covers(channelID string) bool { return l.unlisted || l.unread[channelID] }

func (l *backlog) keep(m *discordgo.Message) {
	l.waiting = append(l.waiting, m)
	l.waiting = l.waiting[max(0, len(l.waiting)-maxHeld):]
}

func (l *backlog) takeWaiting() []*discordgo.Message {
	waiting := l.waiting
	l.waiting = nil
	return waiting
}
