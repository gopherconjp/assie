package routine

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

//go:generate go tool mimic gen -o chat_mock_test.go -pkg routine -skip-ensure . Chat

type ran struct {
	config.Routine
	gaps []store.Gap
	at   time.Time
}

type machine struct {
	*Routines
	chat   *ChatMock
	now    time.Time
	during func(name string)
	ran    []ran
}

func newMachine(t *testing.T, rs ...config.Routine) *machine {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{now: time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local), chat: &ChatMock{SendFunc: func(context.Context, talk.Place, string, string) error { return nil }}}
	m.Routines = &Routines{
		Fixed:    rs,
		File:     &sharedfile.File{Path: filepath.Join(dir, "routines.yaml")},
		Store:    st,
		Chat:     m.chat,
		Log:      slog.New(slog.DiscardHandler),
		Now:      func() time.Time { return m.now },
		Workload: workload.New(3),
		Run: func(_ context.Context, r config.Routine, gaps []store.Gap) {
			m.ran = append(m.ran, ran{r, gaps, m.now})
			if m.during != nil {
				m.during(r.Name)
			}
		},
	}
	m.MarkCaughtUp()
	return m
}

func (m *machine) restart(t *testing.T) *Routines {
	t.Helper()
	st, err := store.Open(filepath.Dir(m.File.Path))
	if err != nil {
		t.Fatal(err)
	}
	return &Routines{Fixed: m.Fixed, File: m.File, Store: st, Chat: m.Chat, Log: m.Log, Now: m.Now, Workload: m.Workload, Run: m.Run}
}

func (m *machine) write(t *testing.T, body string, edited time.Time) {
	t.Helper()
	if err := os.WriteFile(m.File.Path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(m.File.Path, edited, edited); err != nil {
		t.Fatal(err)
	}
}

func (m *machine) names() []string {
	out := make([]string, len(m.ran))
	for i, r := range m.ran {
		out[i] = r.Name
	}
	return out
}

func (m *machine) prompts() []string {
	out := make([]string, len(m.ran))
	for i, r := range m.ran {
		out[i] = r.Prompt
	}
	return out
}

func sent(c *ChatMock) []string {
	out := make([]string, len(c.SendCalls()))
	for i, call := range c.SendCalls() {
		out[i] = call.Text
	}
	return out
}

func (m *machine) saves(t *testing.T, act func()) bool {
	t.Helper()
	path := filepath.Join(filepath.Dir(m.File.Path), "state.json")
	update(t, m.Store, func(*store.State) {})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	act()
	_, err := os.Stat(path)
	return err == nil
}

func logOf(m *machine) *bytes.Buffer {
	var out bytes.Buffer
	m.Log = slog.New(slog.NewTextHandler(&out, nil))
	return &out
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
}

func update(t *testing.T, st *store.Store, fn func(*store.State)) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool { fn(s); return true }); err != nil {
		t.Fatal(err)
	}
}

func blockSaves(t *testing.T, m *machine) (unblock func()) {
	t.Helper()
	blocker := filepath.Join(filepath.Dir(m.File.Path), "state.json.tmp")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
	}
}

func savedState(t *testing.T, m *machine) store.State {
	t.Helper()
	st, err := store.Open(filepath.Dir(m.File.Path))
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func Test_registered_Key(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	cases := []struct {
		r    config.Routine
		want string
	}{
		{config.Routine{Name: "at=09:00 a", Every: 4 * time.Hour}, "every=4h0m0s at=09:00 a"},
		{config.Routine{Name: "復帰", AfterGap: 30 * time.Minute}, "after_gap=30m0s 復帰"},
		{config.Routine{Name: "確認", At: "9:05"}, "at=09:05 確認"},
		{config.Routine{Name: "確認", At: "23:59", Days: []int{5, 1, 0, 1}}, "at=23:59,days=0.1.5 確認"},
	}
	for _, c := range cases {
		c.r.Prompt = "p"
		m.Fixed = []config.Routine{c.r}
		rs, skipped := m.load()
		if len(rs) != 1 || len(skipped) != 0 {
			t.Errorf("%+v: routines=%+v skipped=%v", c.r, rs, skipped)
			continue
		}
		if got := rs[0].Key(); got != c.want {
			t.Errorf("%+v: key=%q want %q", c.r, got, c.want)
		}
	}
}

func TestRoutines_load(t *testing.T) {
	t.Parallel()
	t.Run("routines are told apart by name and schedule", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.now = time.Date(2026, 12, 23, 21, 30, 0, 0, time.Local)
		m.Fixed = []config.Routine{{Name: "確認", At: "12:30", Prompt: "昼"}, {Name: "確認", At: "21:00", Prompt: "夜"}, {Name: "確認", At: "21:00", Prompt: "夜の重なり"}}
		m.write(t, "- {name: 確認, at: \"21:00\", days: [6, 5, 4, 3, 2, 1, 0], prompt: ファイルの重なり}\n- {name: 確認, every: 1h, prompt: 毎時}\n", m.now.Add(-time.Hour))
		rs, skipped := m.load()
		if len(rs) != 3 || len(skipped) != 2 || !strings.Contains(skipped[0].Error(), "config.yaml") || !strings.Contains(skipped[1].Error(), "routines.yaml") {
			t.Fatalf("routines=%+v skipped=%v", rs, skipped)
		}
		m.runDue(t.Context(), t.Context())
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 2 || !strings.Contains(got[0], "夜") || strings.Contains(got[0], "重なり") || !strings.Contains(got[1], "毎時") {
			t.Errorf("ran %q", got)
		}
		m.Store.View(func(s store.State) {
			if len(s.RoutineLast) != 2 || s.RoutineLast["at=21:00 確認"].IsZero() || s.RoutineLast["every=1h0m0s 確認"].IsZero() {
				t.Errorf("last=%v", s.RoutineLast)
			}
		})
	})

	t.Run("skipped reason lists every mistake", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "a", Every: time.Minute, At: "later", Days: []int{7, -1}}}
		want := `config.yaml: routine "a": name and prompt are required
routine "a": set exactly one of every, at or after_gap
routine "a": every must be at least 5m
routine "a": at must be HH:MM
routine "a": days must be 0 (Sunday) to 6 (Saturday), got 7
routine "a": days must be 0 (Sunday) to 6 (Saturday), got -1`
		rs, skipped := m.load()
		if len(rs) != 0 || len(skipped) != 1 || skipped[0].Error() != want {
			t.Errorf("routines=%+v skipped=%v\nwant %s", rs, skipped, want)
		}
	})
}

func TestRoutines_List(t *testing.T) {
	t.Parallel()
	mail := config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}
	m := newMachine(t, mail)
	m.write(t, "- {name: 朝, at: \"09:00\", days: [1, 5], prompt: q}\n- {name: mail, every: 4h, prompt: x}\n", m.now)
	update(t, m.Store, func(s *store.State) { s.RoutineLast["every=4h0m0s mail"] = m.now })
	got, skipped := m.List()
	if len(got) != 2 || len(skipped) != 1 || !strings.Contains(skipped[0].Error(), "duplicate") {
		t.Fatalf("entries=%+v skipped=%v", got, skipped)
	}
	if e := got[0]; e.Name != "mail" || e.Every != mail.Every || e.Source != "config.yaml" || !e.Last.Equal(m.now) {
		t.Errorf("entry=%+v", e)
	}
	if e := got[1]; e.Name != "朝" || e.At != "09:00" || !slices.Equal(e.Days, []int{1, 5}) || e.Source != "routines.yaml" || !e.Last.IsZero() {
		t.Errorf("entry=%+v", e)
	}
}
