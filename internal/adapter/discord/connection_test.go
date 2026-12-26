package discord

import (
	"log/slog"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func Test_connection_quiet(t *testing.T) {
	t.Parallel()
	s := &discordgo.Session{}
	c := newConnection(s, slog.New(slog.DiscardHandler))
	for ago, want := range map[time.Duration]bool{0: false, quietFor - time.Second: false, quietFor + time.Second: true} {
		s.LastHeartbeatAck = time.Now().Add(-ago)
		if got := c.quiet(); got != want {
			t.Errorf("%s: %v", ago, got)
		}
	}
}
