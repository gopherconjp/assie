package watch

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var errDown = errors.New("dial: connection refused")

type daemon struct {
	mu       sync.Mutex
	down     bool
	revives  bool
	swapping bool
	mute     bool
	health   *Health
	asleep   time.Duration
	restarts []time.Time
	notices  []string
	reports  []Report
}

func (d *daemon) watcher(path string) *Watcher {
	return &Watcher{
		Path: path,
		Probe: func(context.Context) (*Health, error) {
			d.mu.Lock()
			asleep := d.asleep
			d.asleep = 0
			d.mu.Unlock()
			time.Sleep(asleep)
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.down {
				return nil, errDown
			}
			return d.health, nil
		},
		Restart: func(context.Context) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.restarts = append(d.restarts, time.Now())
			d.down = !d.revives
			if d.down {
				return errors.New("bootstrap failed")
			}
			return nil
		},
		Swapping: func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.swapping },
		Notify: func(_ context.Context, text string) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.mute {
				return errors.New("discord is down")
			}
			d.notices = append(d.notices, text)
			return nil
		},
		Publish: func(_ context.Context, r Report) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.reports = append(d.reports, r)
			return nil
		},
		Log: slog.New(slog.DiscardHandler),
	}
}

func (d *daemon) lastState() State { return d.reports[len(d.reports)-1].State }

func watching(t *testing.T, d *daemon, fn func(path string, restart func())) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "watch.json")
		var stop func()
		start := func() {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- d.watcher(path).Run(ctx) }()
			stop = func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
			synctest.Wait()
		}
		start()
		d.mu.Lock()
		fn(path, func() { d.mu.Unlock(); stop(); start(); d.mu.Lock() })
		d.mu.Unlock()
		stop()
	})
}

func (d *daemon) pass(t time.Duration) {
	d.mu.Unlock()
	time.Sleep(t)
	synctest.Wait()
	d.mu.Lock()
}

func TestRestartsOnceAfterFiveMinutesOfSilence(t *testing.T) {
	d := &daemon{revives: true}
	watching(t, d, func(string, func()) {
		d.pass(10 * time.Minute)
		d.down = true
		d.pass(5*time.Minute + 30*time.Second)
		if len(d.restarts) != 0 || d.lastState() != Silent {
			t.Fatalf("too early: restarts=%v state=%s", d.restarts, d.lastState())
		}
		d.pass(time.Minute)
		if len(d.restarts) != 1 || d.lastState() != Up {
			t.Fatalf("restarts=%v state=%s", d.restarts, d.lastState())
		}
		if !slices.ContainsFunc(d.reports, func(r Report) bool { return r.State == Down }) {
			t.Error("the page must see the stop before the restart ends")
		}
		d.pass(time.Hour)
	})
	if len(d.restarts) != 1 || len(d.notices) != 1 || !strings.Contains(d.notices[0], "再起動しました") || !strings.Contains(d.notices[0], "最後に応答があったのは") {
		t.Errorf("restarts=%v notices=%q", d.restarts, d.notices)
	}
	if errs := d.reports[len(d.reports)-1].Errors; len(errs) != 1 || errs[0].Kind != stoppedKind {
		t.Errorf("errors=%v", errs)
	}
}

func TestGivesUpOnceAndTellsTheRecovery(t *testing.T) {
	d := &daemon{}
	watching(t, d, func(_ string, restart func()) {
		d.down = true
		d.pass(time.Hour)
		restart()
		d.pass(time.Hour)
		if len(d.restarts) != 1 || len(d.notices) != 1 || !strings.Contains(d.notices[0], "再起動しても戻りません") || !strings.Contains(d.notices[0], "bootstrap failed") {
			t.Fatalf("restarts=%v notices=%q", d.restarts, d.notices)
		}
		if d.lastState() != Down {
			t.Errorf("state=%s", d.lastState())
		}
		d.down = false
		d.pass(time.Hour)
		if len(d.notices) != 2 || !strings.Contains(d.notices[1], "復旧しました") {
			t.Fatalf("notices=%q", d.notices)
		}
		d.down, d.revives = true, true
		d.pass(time.Hour)
		if len(d.restarts) != 2 || len(d.notices) != 3 {
			t.Errorf("the next stop must be handled again: restarts=%v notices=%q", d.restarts, d.notices)
		}
	})
}

func TestShortSilenceIsNotAStop(t *testing.T) {
	d := &daemon{}
	watching(t, d, func(string, func()) {
		for range 3 {
			d.down = true
			d.pass(4 * time.Minute)
			d.down = false
			d.pass(2 * time.Minute)
		}
	})
	if len(d.restarts) != 0 || len(d.notices) != 0 {
		t.Errorf("restarts=%v notices=%q", d.restarts, d.notices)
	}
}

func TestSleepStartsTheCountOver(t *testing.T) {
	d := &daemon{}
	watching(t, d, func(string, func()) {
		d.down = true
		for range 5 {
			d.pass(4 * time.Minute)
			d.asleep = time.Hour
			d.pass(time.Hour + time.Minute)
		}
		if len(d.restarts) != 0 {
			t.Fatalf("restarted right after a sleep: %v", d.restarts)
		}
		d.pass(6 * time.Minute)
	})
	if len(d.restarts) != 1 {
		t.Errorf("restarts=%v", d.restarts)
	}
}

func TestWaitsLongerWhileSwapping(t *testing.T) {
	d := &daemon{swapping: true}
	watching(t, d, func(string, func()) {
		d.pass(time.Minute)
		d.down = true
		d.pass(9 * time.Minute)
		if len(d.restarts) != 0 {
			t.Fatalf("restarted in the middle of a deploy: %v", d.restarts)
		}
		d.pass(3 * time.Minute)
	})
	if len(d.restarts) != 1 {
		t.Errorf("a stuck deploy must not hide the stop: %v", d.restarts)
	}
}

func TestNoticeIsKeptUntilItIsSent(t *testing.T) {
	d := &daemon{mute: true}
	watching(t, d, func(_ string, restart func()) {
		d.down = true
		d.pass(time.Hour)
		restart()
		d.mute = false
		d.pass(2 * time.Minute)
	})
	if len(d.notices) != 1 || !strings.Contains(d.notices[0], "戻りません") {
		t.Errorf("notices=%q", d.notices)
	}
}

func TestKeepsErrorsAcrossRestartsOfTheDaemon(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	d := &daemon{health: &Health{Version: "v1", Errors: []Failure{{At: at, Kind: "reflect"}}}}
	watching(t, d, func(string, func()) {
		d.pass(5 * time.Minute)
		d.health = &Health{Version: "v2", Errors: []Failure{{At: at.Add(time.Hour), Kind: "send"}}}
		d.pass(5 * time.Minute)
	})
	r := d.reports[len(d.reports)-1]
	if r.Health.Version != "v2" || len(r.Health.Errors) != 0 {
		t.Errorf("health=%+v", r.Health)
	}
	if len(r.Errors) != 2 || r.Errors[0].Kind != "reflect" || r.Errors[1].Kind != "send" {
		t.Errorf("errors=%+v", r.Errors)
	}
}

func TestStartsOverWithABrokenRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := (&daemon{}).watcher(path)
	if err := w.load(); err != nil || w.saved.GaveUp {
		t.Errorf("saved=%+v err=%v", w.saved, err)
	}
}
