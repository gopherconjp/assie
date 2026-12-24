package watch

import (
	"fmt"
	"io"
	"log/slog"
	"testing"
)

func TestFailureLogKeepsOnlyTimeAndKind(t *testing.T) {
	l := NewFailureLog(slog.NewTextHandler(io.Discard, nil))
	log := slog.New(l)
	log.Warn("ack")
	log.With("a", 1).WithGroup("g").Error("reflect", "err", "依頼の本文")
	got := l.Failures()
	if len(got) != 1 || got[0].Kind != "reflect" || got[0].At.IsZero() {
		t.Errorf("failures=%+v", got)
	}
	for i := range 2 * keepFailures {
		log.Error(fmt.Sprint(i))
	}
	if got := l.Failures(); len(got) != keepFailures || got[keepFailures-1].Kind != fmt.Sprint(2*keepFailures-1) {
		t.Errorf("failures=%+v", got)
	}
}
