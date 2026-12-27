package discord

import (
	"strconv"
	"testing"
)

func Test_backlog_keep(t *testing.T) {
	t.Parallel()
	var l backlog
	for i := range maxHeld + 2 {
		l.keep(message(strconv.Itoa(i), "500", "alice"))
	}
	if n := len(l.waiting); n != maxHeld || l.waiting[0].ID != "2" {
		t.Errorf("kept %d from %s", n, l.waiting[0].ID)
	}
}

func Test_backlog_takeWaiting(t *testing.T) {
	t.Parallel()
	var l backlog
	l.keep(message("1", "500", "alice"))
	if got := l.takeWaiting(); len(got) != 1 || got[0].ID != "1" {
		t.Errorf("took %v", got)
	}
	if again := l.takeWaiting(); len(again) != 0 {
		t.Errorf("took %v twice", again)
	}
}
