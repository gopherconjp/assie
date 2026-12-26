package discord

import (
	"testing"
	"time"
)

func Test_connection_quiet(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	for ago, want := range map[time.Duration]bool{0: false, quietFor - time.Second: false, quietFor + time.Second: true} {
		b.s.LastHeartbeatAck = time.Now().Add(-ago)
		if got := b.conn.quiet(); got != want {
			t.Errorf("%s: %v", ago, got)
		}
	}
}
