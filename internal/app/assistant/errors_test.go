package assistant

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

func markQuery(status health.FailureStatus, ids ...string) query.Query {
	return queryOf(query.MarkErrors, query.MarkErrorsArgs{Status: string(status), ErrorIDs: ids})
}

func listed(t *testing.T, a *Assistant) []errorView {
	t.Helper()
	var views []errorView
	if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Errors})), &views); err != nil {
		t.Fatal(err)
	}
	return views
}

func TestAssistant_listErrors(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	if out := ask(t, a, query.Query{Name: query.Errors}); out != "[]" {
		t.Errorf("no errors: %s", out)
	}
	writeFile(t, filepath.Join(a.cfg.StateDir, health.RecordName), `{"errors":[{"at":"2026-12-24T09:00:00Z","kind":"stopped"},{"at":"2026-12-24T10:00:00Z","kind":"send","status":"fixing"}]}`)
	at := func(hour int) time.Time { return time.Date(2026, 12, 24, hour, 0, 0, 0, time.UTC) }
	logged := []health.Failure{{At: at(10), Kind: "send"}, {At: at(11), Kind: "reflect"}}
	a.ShowHealth(HealthSources{Failures: func() []health.Failure { return logged }})
	want := []errorView{{ID: logged[1].ID(), At: at(11), Kind: "reflect", Status: health.Unchecked}, {ID: logged[0].ID(), At: at(10), Kind: "send", Status: health.Fixing}, {ID: health.Failure{At: at(9), Kind: "stopped"}.ID(), At: at(9), Kind: "stopped", Status: health.Unchecked}}
	if diff := cmp.Diff(want, listed(t, a)); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	writeFile(t, filepath.Join(a.cfg.StateDir, health.RecordName), "{")
	if _, err := a.answer(t.Context(), query.Query{Name: query.Errors}); err == nil || !strings.Contains(err.Error(), "見張りの記録を読めません") {
		t.Errorf("a missing error must not look like no error: %v", err)
	}
}

func TestAssistant_markErrors(t *testing.T) {
	t.Parallel()
	t.Run("keeps the status after the daemon is replaced", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		writeFile(t, filepath.Join(a.cfg.StateDir, health.RecordName), `{"errors":[{"at":"2026-12-24T09:00:00.000000005Z","kind":"stopped"}]}`)
		logged := health.Failure{At: time.Date(2026, 12, 24, 10, 0, 0, 7, time.UTC), Kind: "send"}
		a.ShowHealth(HealthSources{Failures: func() []health.Failure { return []health.Failure{logged} }})
		stopped := listed(t, a)[1].ID
		for _, s := range health.FailureStatuses {
			if out := ask(t, a, markQuery(s, stopped, logged.ID())); !strings.Contains(out, "2 件") || !strings.Contains(out, string(s)) {
				t.Errorf("out=%q", out)
			}
			if h := a.health(); len(h.Errors) != 2 || h.Errors[0].Status != s || h.Errors[1].Status != s {
				t.Errorf("errors=%+v, want %s", h.Errors, s)
			}
		}
		ask(t, a, markQuery(health.Fixing, stopped))
		if err := st.Flush(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Open(a.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		next := New(a.cfg, reopened, &RunnerMock{}, chat, "/bin/assie", slog.New(slog.DiscardHandler))
		if h := next.health(); len(h.Errors) != 2 || h.Errors[0].Kind != "stopped" || h.Errors[0].Status != health.Fixing {
			t.Errorf("errors=%+v", h.Errors)
		}
		ask(t, next, markQuery(health.Resolved, stopped))
		if es := listed(t, next); len(es) != 2 || es[0].Status != health.Resolved || es[1].Status != health.Resolved {
			t.Errorf("errors=%+v", es)
		}
	})

	t.Run("changes nothing when it refuses", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		f := health.Failure{At: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), Kind: "send"}
		a.ShowHealth(HealthSources{Failures: func() []health.Failure { return []health.Failure{f} }})
		channel := a.talks.turns.talk(talk.Member("c9", "21"))
		inChannel := in(channel, markQuery(health.Resolved, f.ID()))
		for want, q := range map[string]query.Query{
			"unchecked・investigating・fixing・resolved": markQuery("done", f.ID()),
			"ID がありません":                               markQuery(health.Resolved),
			`"0000"`:                                  markQuery(health.Resolved, f.ID(), "0000"),
			"チャンネルの会話":                                inChannel,
		} {
			if q.Turn == "" {
				q = in(a.talks.turns.talk(talk.OwnerDM), q)
			}
			if _, err := a.answer(t.Context(), q); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("want %q: %v", want, err)
			}
		}
		if h := a.health(); len(h.Errors) != 1 || h.Errors[0].Status != "" {
			t.Errorf("errors=%+v", h.Errors)
		}
	})
}
