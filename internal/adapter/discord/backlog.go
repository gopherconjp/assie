package discord

import "github.com/bwmarrin/discordgo"

type backlog struct {
	unlisted bool
	unread   map[string]bool
	waiting  []*discordgo.Message
	from     string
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
