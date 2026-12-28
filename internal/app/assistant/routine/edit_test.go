package routine

import (
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/config"
)

func (m *machine) version(t *testing.T) string {
	t.Helper()
	v, _, err := m.Items()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (m *machine) saved(t *testing.T) string {
	t.Helper()
	b, err := m.File.Current()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRoutines_Items(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(t, "- {name: a, every: 1h, prompt: p}\n- {name: b, every: 1h, prompt: p}\n", m.now)
	v, items, err := m.Items()
	if err != nil || v != sharedfile.Version([]byte(m.saved(t))) || len(items) != 2 || !strings.HasPrefix(items[1], "{name: b") {
		t.Errorf("version=%q items=%q err=%v", v, items, err)
	}
	m.write(t, "- name: a: b\n", m.now)
	if _, _, err = m.Items(); err == nil || !strings.HasPrefix(err.Error(), "routines.yaml を項目に分けられません。") {
		t.Errorf("err=%v", err)
	}
	m.File.Path = t.TempDir()
	if _, _, err = m.Items(); err == nil || !strings.Contains(err.Error(), "を読めません") {
		t.Errorf("err=%v", err)
	}
}

func TestRoutines_Add(t *testing.T) {
	t.Parallel()
	m := newMachine(t, config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "p"})
	watch := config.Routine{Name: "監視", Every: time.Hour, Prompt: "済み: 3"}
	written, err := m.Add(query.AddRoutineArgs{Version: m.version(t), Routine: watch})
	if err != nil || string(written) != m.saved(t) {
		t.Fatalf("written=%q err=%v", written, err)
	}
	if rs, skipped := m.load(); len(rs) != 2 || rs[1].Prompt != watch.Prompt || len(skipped) != 0 {
		t.Errorf("routines=%+v skipped=%v", rs, skipped)
	}
	for _, c := range []struct {
		r    config.Routine
		want string
	}{
		{config.Routine{Name: "短い", Every: time.Minute, Prompt: "p"}, "at least 5m"},
		{config.Routine{Name: "監視", Every: time.Hour, Prompt: "重なり"}, "duplicate"},
		{config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "設定と重なる"}, "duplicate"},
	} {
		if _, err := m.Add(query.AddRoutineArgs{Version: m.version(t), Routine: c.r}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v", c.r.Prompt, err)
		}
	}
	const broken = "- name: a: b\n"
	m.write(t, broken, m.now)
	if _, err := m.Add(query.AddRoutineArgs{Version: sharedfile.Version([]byte(broken)), Routine: watch}); err == nil || m.saved(t) != broken {
		t.Errorf("err=%v file=%q", err, m.saved(t))
	}
}

func TestRoutines_Change(t *testing.T) {
	t.Parallel()
	m := newMachine(t, config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "p"})
	m.write(t, "- {name: a, every: 1h, prompt: p}\n- {name: b, every: 1h, prompt: p}\n", m.now)
	written, err := m.Change(query.ChangeRoutineArgs{Version: m.version(t), Number: 2, Current: "b", Routine: config.Routine{Every: 2 * time.Hour}})
	if err != nil || string(written) != m.saved(t) {
		t.Fatalf("written=%q err=%v", written, err)
	}
	if rs, skipped := m.load(); len(rs) != 3 || rs[2].Every != 2*time.Hour || len(skipped) != 0 {
		t.Errorf("routines=%+v skipped=%v", rs, skipped)
	}
	m.write(t, "-\n"+m.saved(t), m.now)
	if _, err = m.Change(query.ChangeRoutineArgs{Version: m.version(t), Number: 2, Current: "b", Routine: config.Routine{Every: 3 * time.Hour}}); err != nil {
		t.Errorf("an empty item must not shift the numbers: %v", err)
	}
	before := m.saved(t)
	for _, c := range []struct {
		number  int
		current string
		r       config.Routine
		want    string
	}{
		{1, "a", config.Routine{Name: "mail", Every: 4 * time.Hour}, "duplicate"},
		{1, "a", config.Routine{Name: "b", Every: 3 * time.Hour}, "duplicate"},
		{1, "a", config.Routine{Every: time.Minute}, "at least 5m"},
		{1, "a", config.Routine{At: "25:00"}, "HH:MM"},
		{1, "a", config.Routine{AfterGap: time.Hour, At: "09:00"}, "exactly one"},
		{1, "a", config.Routine{Every: time.Hour, AfterGap: time.Hour}, "exactly one"},
		{1, "a", config.Routine{}, "変わるところがありません"},
		{1, "b", config.Routine{Prompt: "q"}, "書き換えていません"},
		{3, "", config.Routine{Prompt: "q"}, "書き換えていません"},
	} {
		if _, err := m.Change(query.ChangeRoutineArgs{Version: m.version(t), Number: c.number, Current: c.current, Routine: c.r}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err=%v", c.r, err)
		}
	}
	if got := m.saved(t); got != before {
		t.Errorf("file=%q want %q", got, before)
	}
}

func TestRoutines_Remove(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(t, "- {name: a, every: 1h, prompt: p}\n- {name: b, every: 1h, prompt: p}\n", m.now)
	if err := m.Remove(query.RemoveRoutineArgs{Version: m.version(t), Number: 1, Current: "b"}); err == nil {
		t.Error("the name must match the number")
	}
	if err := m.Remove(query.RemoveRoutineArgs{Version: m.version(t), Number: 1, Current: "a"}); err != nil {
		t.Fatal(err)
	}
	if got := m.saved(t); strings.Contains(got, "name: a") || !strings.Contains(got, "name: b") {
		t.Errorf("file=%q", got)
	}
}

func TestRoutines_check(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(t, "- {name: 壊れた, every: 30min, prompt: p}\n- {name: 曜日, at: \"9:00\", days: [mon], prompt: p}\n", m.now)
	if _, err := m.Change(query.ChangeRoutineArgs{Version: m.version(t), Number: 1, Current: "壊れた", Routine: config.Routine{Every: 30 * time.Minute}}); err != nil {
		t.Fatalf("a mistake in another routine must not stop the fix: %v", err)
	}
	if rs, skipped := m.load(); len(rs) != 1 || len(skipped) != 1 {
		t.Errorf("routines=%v skipped=%v", rs, skipped)
	}
	if err := m.check([]byte("- name: a: b\n"), 0); err == nil {
		t.Error("a file that cannot be read must be refused")
	}
}
