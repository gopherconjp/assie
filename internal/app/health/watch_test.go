package health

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

	"github.com/google/go-cmp/cmp"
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
	takes    time.Duration
	returns  time.Duration
	record   string
	offline  bool
	restarts []time.Time
	notices  []string
	reports  []Report
}

func (d *daemon) watcher(path string) *Watcher {
	return &Watcher{
		Path: path,
		Probe: func(context.Context) (*Health, error) {
			d.mu.Lock()
			asleep := d.asleep + d.takes
			d.asleep = 0
			d.mu.Unlock()
			time.Sleep(asleep)
			d.mu.Lock()
			defer d.mu.Unlock()
			if len(d.restarts) > 0 && d.returns > 0 && time.Since(d.restarts[0]) >= d.returns {
				d.down = false
			}
			if d.down {
				return nil, errDown
			}
			return d.health, nil
		},
		Restart: func(context.Context) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.restarts = append(d.restarts, time.Now())
			b, _ := os.ReadFile(path)
			d.record = string(b)
			d.down = !d.revives
			if d.down && d.returns == 0 {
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
			if d.offline {
				return errors.New("no network")
			}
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

func TestWatcher_Run(t *testing.T) {
	t.Parallel()
	t.Run("restarts once after five minutes of silence", func(t *testing.T) {
		t.Parallel()
		d := &daemon{revives: true}
		var answered time.Time
		watching(t, d, func(string, func()) {
			d.pass(10*time.Minute + 30*time.Second)
			answered = time.Now().Add(-30 * time.Second)
			d.down = true
			d.pass(5 * time.Minute)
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
		if len(d.restarts) != 1 || len(d.notices) != 1 || !strings.Contains(d.notices[0], "再起動しました") || !strings.Contains(d.notices[0], "最後に応答があったのは "+answered.Local().Format("1/2 15:04")+" です。") {
			t.Errorf("restarts=%v notices=%q", d.restarts, d.notices)
		}
		if errs := d.reports[len(d.reports)-1].Errors; len(errs) != 1 || errs[0].Kind != stoppedKind {
			t.Errorf("errors=%v", errs)
		}
	})

	t.Run("gives up once and tells the recovery", func(t *testing.T) {
		t.Parallel()
		d := &daemon{}
		watching(t, d, func(_ string, restart func()) {
			d.down = true
			d.pass(time.Hour)
			restart()
			d.pass(time.Hour)
			if len(d.restarts) != 1 || len(d.notices) != 1 || !strings.Contains(d.notices[0], "再起動しても戻りません") || !strings.Contains(d.notices[0], "エラー: bootstrap failed") {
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
	})

	t.Run("short silence is not a stop", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("sleep starts the count over", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("nap longer than three intervals starts the count over", func(t *testing.T) {
		t.Parallel()
		d := &daemon{}
		watching(t, d, func(string, func()) {
			d.down = true
			for range 5 {
				d.pass(3 * time.Minute)
				d.asleep = 90 * time.Second
				d.pass(150 * time.Second)
			}
		})
		if len(d.restarts) != 0 {
			t.Errorf("restarts=%v", d.restarts)
		}
	})

	t.Run("waits longer while swapping", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("ends when the daemon is replaced", func(t *testing.T) {
		t.Parallel()
		old := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		for _, c := range []struct {
			name     string
			before   *Health
			after    *Health
			swapping bool
			ends     bool
		}{
			{"deployed", &Health{StartedAt: old}, &Health{StartedAt: old.Add(time.Hour)}, false, true},
			{"back to an earlier start", &Health{StartedAt: old}, &Health{StartedAt: old.Add(-time.Hour)}, false, true},
			{"in the middle of a deploy", &Health{StartedAt: old}, &Health{StartedAt: old.Add(time.Hour)}, true, false},
			{"same daemon in another zone", &Health{StartedAt: old}, &Health{StartedAt: old.In(time.FixedZone("JST", 9*60*60))}, false, false},
			{"from a version without health", nil, &Health{StartedAt: old}, false, false},
			{"to a version without health", &Health{StartedAt: old}, nil, false, false},
			{"to a version without the start time", &Health{StartedAt: old}, &Health{Version: "v2"}, false, false},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					d := &daemon{health: c.before}
					path := filepath.Join(t.TempDir(), "watch.json")
					ctx, cancel := context.WithCancel(t.Context())
					done := make(chan error, 1)
					go func() { done <- d.watcher(path).Run(ctx) }()
					time.Sleep(every + every/2)
					d.mu.Lock()
					if len(d.reports) != 2 {
						t.Errorf("reports=%d before the change", len(d.reports))
					}
					d.health, d.swapping = c.after, c.swapping
					d.mu.Unlock()
					time.Sleep(every)
					synctest.Wait()
					if len(done) == 1 != c.ends {
						t.Errorf("ended=%v", len(done) == 1)
					}
					if len(d.reports) != 3 {
						t.Errorf("reports=%d, the change must be reported first", len(d.reports))
					}
					cancel()
					if err := <-done; errors.Is(err, ErrReplaced) != c.ends || !c.ends && err != nil {
						t.Errorf("err=%v", err)
					}
				})
			})
		}
	})

	t.Run("ends once the deploy is done", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
			d := &daemon{health: &Health{StartedAt: at}}
			done := make(chan error, 1)
			go func() { done <- d.watcher(filepath.Join(t.TempDir(), "watch.json")).Run(t.Context()) }()
			time.Sleep(every / 2)
			d.mu.Lock()
			d.health, d.swapping = &Health{StartedAt: at.Add(time.Hour)}, true
			d.mu.Unlock()
			time.Sleep(3 * every)
			d.mu.Lock()
			d.swapping = false
			d.mu.Unlock()
			if err := <-done; !errors.Is(err, ErrReplaced) {
				t.Errorf("err=%v", err)
			}
		})
	})

	t.Run("notice is kept until it is sent", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("keeps errors across restarts of the daemon", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("updates the status of a recorded error", func(t *testing.T) {
		t.Parallel()
		at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
		d := &daemon{health: &Health{Errors: []Failure{{At: at, Kind: "send"}}}}
		shows := func(want FailureStatus) {
			t.Helper()
			if errs := d.reports[len(d.reports)-1].Errors; len(errs) != 1 || errs[0].Kind != "send" || errs[0].Status != want {
				t.Errorf("errors=%+v, want one %s", errs, want)
			}
		}
		watching(t, d, func(_ string, restart func()) {
			shows(Unchecked)
			for _, s := range []FailureStatus{Investigating, Fixing, Resolved} {
				d.health = &Health{Errors: []Failure{{At: at, Kind: "send", Status: s}}}
				d.pass(2 * time.Minute)
				shows(s)
			}
			d.health = &Health{}
			restart()
			d.pass(2 * time.Minute)
			shows(Resolved)
		})
	})

	t.Run("counts the silence whatever the probe takes", func(t *testing.T) {
		t.Parallel()
		d := &daemon{revives: true, takes: 7 * time.Second}
		watching(t, d, func(string, func()) {
			d.down = true
			d.pass(8 * time.Minute)
		})
		if len(d.restarts) != 1 {
			t.Errorf("restarts=%v", d.restarts)
		}
	})

	t.Run("restart is recorded before it runs", func(t *testing.T) {
		t.Parallel()
		d := &daemon{}
		watching(t, d, func(string, func()) {
			d.down = true
			d.pass(7 * time.Minute)
		})
		if !strings.Contains(d.record, `"restarted":true`) {
			t.Errorf("record=%s", d.record)
		}
	})

	t.Run("watch killed during the restart does not restart again", func(t *testing.T) {
		t.Parallel()
		for _, back := range []bool{false, true} {
			d := &daemon{down: true}
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "watch.json")
				if err := os.WriteFile(path, []byte(`{"restarted":true}`), 0o600); err != nil {
					t.Fatal(err)
				}
				d.down = !back
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()
				if err := d.watcher(path).Run(ctx); err != nil {
					t.Fatal(err)
				}
			})
			want := "再起動しても戻りません"
			if back {
				want = "再起動しました"
			}
			if len(d.restarts) != 0 || len(d.notices) != 1 || !strings.Contains(d.notices[0], want) {
				t.Errorf("back=%v restarts=%v notices=%q", back, d.restarts, d.notices)
			}
			if !back && (strings.Contains(d.notices[0], "最後に応答") || strings.Contains(d.notices[0], "エラー")) {
				t.Errorf("nothing is known about the last answer or an error: %q", d.notices[0])
			}
		}
	})

	t.Run("waits two minutes for the restarted daemon", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			returns time.Duration
			notices []string
		}{
			{110 * time.Second, []string{"再起動しました"}},
			{130 * time.Second, []string{"再起動しても戻りません", "復旧しました"}},
		} {
			d := &daemon{returns: c.returns}
			watching(t, d, func(string, func()) {
				d.down = true
				d.pass(15 * time.Minute)
			})
			if len(d.restarts) != 1 || !slices.EqualFunc(d.notices, c.notices, strings.Contains) {
				t.Errorf("%s: restarts=%v notices=%q", c.returns, d.restarts, d.notices)
			}
			if strings.Contains(d.notices[0], "エラー") {
				t.Errorf("the restart did not fail: %q", d.notices[0])
			}
		}
	})

	t.Run("stopping the watch says nothing", func(t *testing.T) {
		t.Parallel()
		d := &daemon{}
		w := d.watcher(filepath.Join(t.TempDir(), "watch.json"))
		ctx, cancel := context.WithCancel(t.Context())
		w.Probe = func(context.Context) (*Health, error) { cancel(); return nil, errDown }
		if err := w.Run(ctx); err != nil || len(d.reports) != 0 || len(d.notices) != 0 {
			t.Errorf("reports=%v notices=%q err=%v", d.reports, d.notices, err)
		}
	})

	t.Run("watches without the page", func(t *testing.T) {
		t.Parallel()
		for name, change := range map[string]func(*Watcher, *daemon){
			"no page":          func(w *Watcher, _ *daemon) { w.Publish = nil },
			"unreachable page": func(_ *Watcher, d *daemon) { d.offline = true },
		} {
			d := &daemon{down: true, revives: true}
			synctest.Test(t, func(t *testing.T) {
				w := d.watcher(filepath.Join(t.TempDir(), "watch.json"))
				change(w, d)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()
				if err := w.Run(ctx); err != nil {
					t.Fatal(err)
				}
			})
			if len(d.restarts) != 1 || len(d.notices) != 1 {
				t.Errorf("%s: restarts=%v notices=%q", name, d.restarts, d.notices)
			}
		}
	})
}

func TestWatcher_load(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "watch.json")
	if err := os.WriteFile(path, []byte(`{"gave_up":true,"notices":["x"],"last_alive":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := (&daemon{}).watcher(path)
	if err := w.load(); err != nil || w.saved.GaveUp || len(w.saved.Notices) != 0 {
		t.Errorf("saved=%+v err=%v", w.saved, err)
	}
	if err := (&daemon{}).watcher(t.TempDir()).Run(t.Context()); err == nil || !strings.Contains(err.Error(), "read the watch record") {
		t.Errorf("an unreadable record must stop the watch: %v", err)
	}
}

func TestRecordedFailures(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, record, err string
		want              []Failure
	}{
		{"no record", "", "", nil},
		{"record without the status", `{"errors":[{"at":"2026-12-24T18:00:00+09:00","kind":"send"}]}`, "", []Failure{{At: at, Kind: "send"}}},
		{"record with the status", `{"errors":[{"at":"2026-12-24T09:00:00Z","kind":"send","status":"fixing"}]}`, "", []Failure{{At: at, Kind: "send", Status: Fixing}}},
		{"broken record", `{`, "parse the watch record", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), RecordName)
			if c.record != "" {
				if err := os.WriteFile(path, []byte(c.record), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := RecordedFailures(path)
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
			if (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("err=%v", err)
			}
		})
	}
}

func TestWatcher_probe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := (&daemon{}).watcher(filepath.Join(t.TempDir(), "watch.json"))
		w.Probe = func(ctx context.Context) (*Health, error) { <-ctx.Done(); return nil, ctx.Err() }
		start := time.Now()
		if w.probe(t.Context()) || time.Since(start) != callTimeout || callTimeout > every {
			t.Errorf("took %s", time.Since(start))
		}
	})
}

func TestWatcher_collect(t *testing.T) {
	t.Parallel()
	w := (&daemon{}).watcher("")
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for i := range keepFailures + 5 {
		w.collect([]Failure{{At: at.Add(time.Duration(i) * time.Minute), Kind: "send"}})
	}
	if es := w.saved.Errors; len(es) != keepFailures || !es[0].At.Equal(at.Add(5*time.Minute)) {
		t.Errorf("errors=%v", es)
	}
}
