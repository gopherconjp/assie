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

func Test_connection_refresh(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		ready, quiet bool
		want         int
	}{
		{"before the first connection", false, true, 0},
		{"still talking", true, false, 0},
		{"quiet", true, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b, _ := newBareBot(t)
			closed := 0
			b.s.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { closed++ })
			b.s.LastHeartbeatAck = time.Now()
			if c.quiet {
				b.s.LastHeartbeatAck = time.Now().Add(-2 * quietFor)
			}
			if c.ready {
				b.conn.sawReady()
			}
			b.conn.refresh()
			if closed != c.want {
				t.Errorf("closed %d times, want %d", closed, c.want)
			}
		})
	}
}
