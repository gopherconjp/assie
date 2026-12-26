package health

import (
	"io"
	"log/slog"
	"strconv"
	"testing"
)

func TestFailureLog_Failures(t *testing.T) {
	l := NewFailureLog(slog.NewTextHandler(io.Discard, nil)) //nolint:sloglint
	log := slog.New(l)
	log.Warn("ack")
	log.With("a", 1).WithGroup("g").Error("reflect", "err", "依頼の本文")
	got := l.Failures()
	if len(got) != 1 || got[0].Kind != "reflect" || got[0].At.IsZero() {
		t.Errorf("failures=%+v", got)
	}
	for i := range 2 * keepFailures {
		log.Error(strconv.Itoa(i))
	}
	if got := l.Failures(); len(got) != keepFailures || got[keepFailures-1].Kind != strconv.Itoa(2*keepFailures-1) {
		t.Errorf("failures=%+v", got)
	}
}
