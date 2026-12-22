package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/discord-agent/internal/store"
)

func setLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
}

func TestPromptsShowLocalTime(t *testing.T) {
	setLocal(t, time.FixedZone("JST", 9*60*60))
	ev := event("1", "明日の朝に集合")
	ev.Timestamp = time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	prompts := map[string]string{
		"reader":    readerPrompt("", "", nil, nil, []store.Event{ev}),
		"reflector": reflectorPrompt("", "", nil, nil, []summarized{{Event: ev, Summary: "集合の連絡"}}),
		"fetch":     FormatEvents([]store.Event{ev}),
	}
	for name, p := range prompts {
		if !strings.Contains(p, `"time": "12/23 05:00 +09:00"`) {
			t.Errorf("%s must show local time: %s", name, p)
		}
	}
}
