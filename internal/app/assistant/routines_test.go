package assistant

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func takes(m *machine, d map[string]time.Duration) (started func() []string) {
	var log []string
	m.llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		for name, took := range d {
			if strings.Contains(req.Prompt, "「"+name+"」") {
				log = append(log, name+" "+m.now.Format("15:04"))
				m.now = m.now.Add(took)
			}
		}
		return claude.Result{Text: prompt.NoReport}, nil
	}
	return func() []string { return log }
}

func Test_routines_runDue(t *testing.T) {
	t.Parallel()
	t.Run("last is when each routine started", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t,
			config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
			config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
		start := m.now
		takes(m, map[string]time.Duration{"a": 20 * time.Minute, "b": 20 * time.Minute})
		m.routines.runDue(t.Context(), t.Context())
		m.st.View(func(s store.State) {
			a, b := s.RoutineLast["every=4h0m0s a"], s.RoutineLast["every=4h0m0s b"]
			if !a.Equal(start) || !b.Equal(start.Add(20*time.Minute)) {
				t.Errorf("a=%v b=%v", a, b)
			}
		})
	})

	for _, c := range []struct {
		name     string
		now      time.Time
		routines []config.Routine
		takes    map[string]time.Duration
		want     []string
	}{
		{"routine that comes due meanwhile runs in the same round", time.Date(2026, 12, 24, 8, 59, 0, 0, time.Local), []config.Routine{{Name: "朝", At: "09:00", Prompt: "p"}, {Name: "a", Every: 4 * time.Hour, Prompt: "p"}, {Name: "b", Every: 4 * time.Hour, Prompt: "p"}}, map[string]time.Duration{"朝": time.Minute, "a": 40 * time.Minute, "b": 40 * time.Minute}, []string{"a 08:59", "朝 09:39", "b 09:40"}},
		{"routine longer than its interval does not hold back the others", time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local), []config.Routine{{Name: "a", Every: 5 * time.Minute, Prompt: "p"}, {Name: "b", Every: 5 * time.Minute, Prompt: "p"}}, map[string]time.Duration{"a": 10 * time.Minute, "b": 10 * time.Minute}, []string{"a 23:00", "b 23:10"}},
		{"routine due at the start runs however long it waits", time.Date(2026, 12, 24, 9, 50, 0, 0, time.Local), []config.Routine{{Name: "a", Every: 4 * time.Hour, Prompt: "p"}, {Name: "朝", At: "09:00", Prompt: "p"}}, map[string]time.Duration{"a": 15 * time.Minute, "朝": time.Minute}, []string{"a 09:50", "朝 10:05"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, c.routines...)
			m.now = c.now
			started := takes(m, c.takes)
			m.routines.runDue(t.Context(), t.Context())
			if got := started(); !slices.Equal(got, c.want) {
				t.Errorf("started=%q want %q", got, c.want)
			}
		})
	}

	t.Run("no routine starts after the stop signal", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t,
			config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
			config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
		untilStop, stop := context.WithCancel(t.Context())
		m.llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			stop()
			return claude.Result{Text: prompt.NoReport}, nil
		}
		m.routines.runDue(untilStop, t.Context())
		m.routines.runDue(untilStop, t.Context())
		if n := len(m.llm.RunCalls()); n != 1 {
			t.Errorf("ran %d times", n)
		}
		m.routines.runDue(t.Context(), t.Context())
		if got := prompts(m.llm); len(got) != 2 || !strings.Contains(got[1], "「b」") {
			t.Errorf("the rest must run after a restart: %q", got)
		}
	})

	t.Run("routine runs once when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, _ := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		blockSaves(t, a)
		a.routines.runDue(t.Context(), t.Context())
		a.routines.runDue(t.Context(), t.Context())
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("routine ran %d times", n)
		}
	})

	t.Run("routine no report is silent", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			return claude.Result{Text: prompt.NoReport}, nil
		}}
		a, st, chat := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		a.routines.runDue(context.Background(), context.Background())
		a.routines.runDue(context.Background(), context.Background())
		if len(llm.RunCalls()) != 1 {
			t.Errorf("routine ran %d times", len(llm.RunCalls()))
		}
		if got := sent(chat); len(got) != 0 {
			t.Errorf("sent=%v", got)
		}
		st.View(func(s store.State) {
			if s.RoutineLast["every=1h0m0s mail"].IsZero() {
				t.Error("last run not recorded")
			}
		})
	})

	t.Run("routines file is read each time", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			return claude.Result{Text: prompt.NoReport}, nil
		}}
		a, _, _ := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		a.routines.runDue(context.Background(), context.Background())
		yaml := "- name: 朝の確認\n  every: 1h\n  prompt: 予定を見る\n- name: mail\n  every: 1h\n  prompt: 重複\n- name: 壊れた\n  every: 1m\n  prompt: x\n"
		if err := os.WriteFile(a.cfg.RoutinesPath(), []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		a.routines.runDue(context.Background(), context.Background())
		var prompts []string
		for _, r := range reqs(llm) {
			prompts = append(prompts, r.Prompt)
		}
		if len(prompts) != 2 || !strings.Contains(prompts[1], "予定を見る") {
			t.Errorf("prompts=%q", prompts)
		}
	})

	t.Run("routines continue past skipped", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, _ := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		a.routines.runDue(t.Context(), t.Context())
		yaml := "- {name: broken, every: 1m, prompt: x}\n- {name: mail, every: 1h, prompt: dup}\n- {name: a, every: 1h, prompt: first}\n- {name: z, every: 1h, prompt: last}\n"
		writeRoutines(t, a, yaml, time.Now().Add(-time.Hour))
		if _, skipped := a.routines.load(); len(skipped) != 2 {
			t.Errorf("skipped=%v", skipped)
		}
		a.routines.runDue(t.Context(), t.Context())
		if n := len(llm.RunCalls()); n != 3 {
			t.Errorf("runs=%d", n)
		}
	})

	t.Run("broken routine in config does not stop the others", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, chat := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "too often", Every: time.Minute, Prompt: "p1"}, {Name: "Sunday as 7", At: "09:00", Days: []int{7}, Prompt: "p2"}, {Name: "mail", Every: time.Hour, Prompt: "p3"}}
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], "p3") {
			t.Errorf("ran %q", got)
		}
		got := sent(chat)
		if len(got) != 1 || !strings.HasPrefix(got[0], skippedNotice) {
			t.Fatalf("sent=%q", got)
		}
		for _, want := range []string{`config.yaml: routine "too often": every must be at least 5m`, `config.yaml: routine "Sunday as 7": days must be`} {
			if !strings.Contains(got[0], "\n- "+want) {
				t.Errorf("notice %q missing %q", got[0], want)
			}
		}
	})

	t.Run("mistyped routine value does not stop the others", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, chat := newAgent(t, llm)
		yaml := "- {name: often, every: 30min, prompt: p1}\n- {name: mail, every: 1h, prompt: p2}\n"
		writeFile(t, a.cfg.RoutinesPath(), yaml)
		a.routines.runDue(t.Context(), t.Context())
		writeFile(t, a.cfg.RoutinesPath(), "\n"+yaml)
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], "p2") {
			t.Errorf("ran %q", got)
		}
		if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "\n- routines.yaml: routine \"often\": cannot unmarshal !!str `30min`") {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("removed routine does not run from the old list", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, _, _ := newAgent(t, llm)
		write := func(body string) { writeRoutines(t, a, body, time.Now().Add(-time.Hour)) }
		const first = "- {name: a, every: 1h, prompt: 一}\n"
		write(first + "- {name: b, every: 1h, prompt: 二}\n- {name: c, every: 1h, prompt: 三}\n")
		llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			write(first + "- {name: c, every: 1h, prompt: 直した}\n")
			return claude.Result{Text: prompt.NoReport}, nil
		}
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 2 || !strings.Contains(got[0], "一") || !strings.Contains(got[1], "直した") {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("saves the wall clock", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
		a.routines.fixed = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
		a.routines.beat()
		a.routines.runDue(t.Context(), t.Context())
		st.View(func(s store.State) { wallClock(t, s.RoutineLast["every=4h0m0s mail"]) })
	})

	t.Run("logs a start it could not save", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, st, _ := newAgent(t, llm)
		log := logOf(a)
		a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		a.routines.runDue(t.Context(), t.Context())
		if strings.Contains(log.String(), "level=ERROR") {
			t.Errorf("log=%s", log)
		}
		update(t, st, func(s *store.State) { clear(s.RoutineLast) })
		defer blockSaves(t, a)()
		a.routines.runDue(t.Context(), t.Context())
		hasLog(t, log, `level=ERROR msg=routine name=mail err=`)
		if n := len(llm.RunCalls()); n != 2 {
			t.Errorf("ran %d times", n)
		}
	})
}

func Test_routines_run(t *testing.T) {
	t.Parallel()
	t.Run("reports", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			text string
			err  error
			want []string
		}{
			{" 2 件あります\n", nil, []string{"【mail】\n2 件あります"}},
			{"\n", nil, nil},
			{" " + prompt.NoReport + "\n", nil, nil},
			{"確認し終えた。まだ書いていない\n\n" + prompt.NoReport + " \n\n", nil, nil},
			{prompt.NoReport + "\n確認し終えた\n" + prompt.NoReport, nil, nil},
			{"前回は " + prompt.NoReport + " と返した", nil, []string{"【mail】\n前回は " + prompt.NoReport + " と返した"}},
			{"2 件あります\n前回は " + prompt.NoReport, nil, []string{"【mail】\n2 件あります\n前回は " + prompt.NoReport}},
			{prompt.NoReport + "\n\n2 件あります\n  - a", nil, []string{"【mail】\n2 件あります\n  - a"}},
			{"2 件あります\r\n" + prompt.NoReport + "\r\n- a", nil, []string{"【mail】\n2 件あります\r\n- a"}},
			{"", errors.New("timeout"), []string{"【mail】\n実行に失敗しました: timeout"}},
			{prompt.NoReport, errors.New("timeout\n" + prompt.NoReport), []string{"【mail】\n実行に失敗しました: timeout\n" + prompt.NoReport}},
		}
		for _, c := range cases {
			llm := replies(claude.Result{Text: c.text}, c.err)
			a, _, chat := newAgent(t, llm)
			a.routines.run(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"})
			if got := sent(chat); !slices.Equal(got, c.want) {
				t.Errorf("%q: sent=%q", c.text, got)
			}
			if resumed := reqs(llm)[0].Resume; resumed != "" {
				t.Errorf("a routine starts anew, but resumed %q", resumed)
			}
			if p := reqs(llm)[0].Prompt; !strings.Contains(p, "「mail」") || !strings.Contains(p, "メールを見る") || !strings.Contains(p, prompt.NoReport) {
				t.Errorf("prompt=%q", p)
			}
		}
	})

	t.Run("routine logs what it did not send", func(t *testing.T) {
		t.Parallel()
		for text, want := range map[string]string{
			"まだ決まっていない\n" + prompt.NoReport: `msg="routine not reported" name=mail text=まだ決まっていない`,
			prompt.NoReport: "",
		} {
			a, _, _ := newAgent(t, replies(claude.Result{Text: text}, nil))
			log := logOf(a)
			a.routines.run(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"})
			if got := log.String(); !strings.Contains(got, want) || strings.Contains(got, "routine not reported") != (want != "") {
				t.Errorf("%q: log=%q", text, got)
			}
		}
	})

	t.Run("routine asks and reports when stopped", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := &RunnerMock{}
			ctx, a, st, chat := stoppedByPosts(t, llm)
			a.routines.fixed = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
			llm.RunFunc = func(runCtx context.Context, req claude.Request) (claude.Result, error) {
				if _, err := a.answer(ctx, from(req, mergeQuery("x"))); err != nil {
					t.Error(err)
				}
				return claude.Result{Text: "見ました"}, runCtx.Err()
			}
			a.Run(ctx)
			if qs := questions(st); len(qs) != 1 || qs[0].MessageID != "question" {
				t.Errorf("questions=%+v", qs)
			}
			if got := sent(chat); !slices.Equal(got, []string{"【monitor】\n見ました"}) {
				t.Errorf("sent=%q", got)
			}
		})
	})

	t.Run("logs a report it could not send", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, replies(claude.Result{Text: "2 件あります"}, nil))
		log := logOf(a)
		r := config.Routine{Name: "mail", Prompt: "メールを見る"}
		a.routines.run(t.Context(), r)
		if got := chat.SendCalls(); len(got) != 1 || got[0].ReplyTo != "" || log.Len() != 0 {
			t.Errorf("sent=%+v log=%s", got, log)
		}
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.routines.run(t.Context(), r)
		hasLog(t, log, `level=ERROR msg="routine send" name=mail err=closed`)
	})
}

func Test_routines_work(t *testing.T) {
	t.Parallel()
	t.Run("conversation does not wait for a routine", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, slowRoutine(10*time.Minute))
			a.agent.cfg.Timeout = 20 * time.Minute
			a.routines.fixed = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
			stop := running(t.Context(), a)
			time.Sleep(routineCheckEvery + time.Second)
			if err := a.Converse(t.Context(), Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := sent(chat); !slices.Equal(got, []string{"返事"}) {
				t.Errorf("sent=%q", got)
			}
			stop()
			if got := sent(chat); !slices.Equal(got, []string{"返事", "【monitor】\n見ました"}) {
				t.Errorf("a running routine must finish before the daemon stops: %q", got)
			}
		})
	})

	t.Run("routines run one at a time", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := slowRoutine(10 * time.Minute)
			a, _, _ := newAgent(t, llm)
			a.routines.fixed = []config.Routine{{Name: "a", Every: time.Hour, Prompt: "p"}, {Name: "b", Every: time.Hour, Prompt: "p"}}
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(routineCheckEvery + 9*time.Minute)
			if n := len(llm.RunCalls()); n != 1 {
				t.Errorf("runs=%d", n)
			}
			time.Sleep(2 * time.Minute)
			if n := len(llm.RunCalls()); n != 2 {
				t.Errorf("runs=%d", n)
			}
		})
	})
}

func Test_routines_changing(t *testing.T) {
	t.Parallel()
	t.Run("boundaries", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		if a.routines.changing() {
			t.Error("no file must not hold routines back")
		}
		edited := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
		writeRoutines(t, a, "", edited)
		for age, want := range map[time.Duration]bool{-time.Second: false, 0: true, routineSettle - time.Second: true, routineSettle: false} {
			a.now = func() time.Time { return edited.Add(age) }
			if got := a.routines.changing(); got != want {
				t.Errorf("age=%v got=%v", age, got)
			}
		}
	})

	t.Run("routines wait until the file settles", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: prompt.NoReport}, nil)
			a, _, _ := newAgent(t, llm)
			writeRoutines(t, a, "- {name: a, every: 1h, prompt: p}\n", time.Now().Add(routineCheckEvery/2))
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(routineCheckEvery + time.Second)
			if n := len(llm.RunCalls()); n != 0 {
				t.Errorf("ran %d times from a file that was just edited", n)
			}
			time.Sleep(routineCheckEvery)
			if n := len(llm.RunCalls()); n != 1 {
				t.Errorf("runs=%d", n)
			}
		})
	})

	t.Run("later routines wait when the file changes meanwhile", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, _, _ := newAgent(t, llm)
		const both = "- {name: a, every: 1h, prompt: 一}\n- {name: b, every: 1h, prompt: 二}\n"
		writeRoutines(t, a, both, time.Now().Add(-time.Hour))
		llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			writeRoutines(t, a, both, time.Now())
			return claude.Result{Text: prompt.NoReport}, nil
		}
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 1 {
			t.Errorf("ran while the file was being edited: %q", got)
		}
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 2 || !strings.Contains(got[1], "二") {
			t.Errorf("the rest must run later: %q", got)
		}
	})
}

func Test_routines_reportSkipped(t *testing.T) {
	t.Parallel()
	t.Run("skipped routines are told once", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, st, chat := newAgent(t, llm)
		a.routines.fixed = []config.Routine{{Name: "a", Every: time.Minute, Prompt: "p"}}
		var failing error
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return failing }
		failing = errors.New("discord is down")
		a.routines.runDue(t.Context(), t.Context())
		failing = nil
		if len(sent(chat)) != 1 {
			t.Fatalf("sent=%q", sent(chat))
		}
		a.routines.runDue(t.Context(), t.Context())
		a.routines.runDue(t.Context(), t.Context())
		if got := sent(chat); len(got) != 2 {
			t.Fatalf("a failed notice is sent again, a delivered one is not: %q", got)
		}
		b := New(a.cfg, st, llm, chat, "/bin/assie", a.log)
		b.routines.fixed = a.routines.fixed
		b.routines.runDue(t.Context(), t.Context())
		if got := sent(chat); len(got) != 2 {
			t.Errorf("told again after a restart: %q", got)
		}
		writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
		b.routines.runDue(t.Context(), t.Context())
		b.routines.runDue(t.Context(), t.Context())
		got := sent(chat)
		if len(got) != 3 || !strings.Contains(got[2], "routines.yaml") || strings.Contains(got[2], "at least 5m") {
			t.Fatalf("only the new reason is told: %q", got)
		}
		writeFile(t, a.cfg.RoutinesPath(), "[]\n")
		b.routines.runDue(t.Context(), t.Context())
		writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
		b.routines.runDue(t.Context(), t.Context())
		if got := sent(chat); len(got) != 4 {
			t.Errorf("a mistake that came back is told again: %q", got)
		}
	})

	t.Run("second routine with the same reason is told", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, chat := newAgent(t, llm)
		broken := "- {name: 確認, at: \"12:30\", days: [7], prompt: 昼}\n"
		writeFile(t, a.cfg.RoutinesPath(), broken)
		a.routines.runDue(t.Context(), t.Context())
		writeFile(t, a.cfg.RoutinesPath(), broken+"- {name: 確認, at: \"21:00\", days: [7], prompt: 夜}\n")
		a.routines.runDue(t.Context(), t.Context())
		a.routines.runDue(t.Context(), t.Context())
		got := sent(chat)
		if len(got) != 2 || strings.Count(got[1], "\n- ") != 1 || !strings.Contains(got[1], "got 7") {
			t.Errorf("the second routine is told once, without the first: %q", got)
		}
	})

	t.Run("logs what it could not tell or save", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, &RunnerMock{})
		log := logOf(a)
		a.routines.reportSkipped(t.Context(), []error{errors.New("typo")})
		if got := chat.SendCalls(); len(got) != 1 || got[0].ReplyTo != "" {
			t.Errorf("sent=%+v", got)
		}
		if saved := savedState(t, a).RoutineSkip; !slices.Equal(saved, []string{"typo"}) {
			t.Errorf("saved=%q", saved)
		}
		hasLog(t, log, `level=WARN msg="skipped routine" reason=typo`)
		if strings.Contains(log.String(), "level=ERROR") {
			t.Errorf("log=%s", log)
		}
		defer blockSaves(t, a)()
		a.routines.reportSkipped(t.Context(), nil)
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.routines.reportSkipped(t.Context(), []error{errors.New("typo")})
		hasLog(t, log, `level=ERROR msg="save skipped routines" err=`, `level=ERROR msg="send skipped routines" err=closed`)
	})
}

func Test_registered_Key(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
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
		a.routines.fixed = []config.Routine{c.r}
		rs, skipped := a.routines.load()
		if len(rs) != 1 || len(skipped) != 0 {
			t.Errorf("%+v: routines=%+v skipped=%v", c.r, rs, skipped)
			continue
		}
		if got := rs[0].Key(); got != c.want {
			t.Errorf("%+v: key=%q want %q", c.r, got, c.want)
		}
	}
}

func Test_routines_load(t *testing.T) {
	t.Parallel()
	t.Run("routines are told apart by name and schedule", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, st, _ := newAgent(t, llm)
		a.now = func() time.Time { return time.Date(2026, 12, 23, 21, 30, 0, 0, time.Local) }
		a.routines.fixed = []config.Routine{{Name: "確認", At: "12:30", Prompt: "昼"}, {Name: "確認", At: "21:00", Prompt: "夜"}, {Name: "確認", At: "21:00", Prompt: "夜の重なり"}}
		writeFile(t, a.cfg.RoutinesPath(), "- {name: 確認, at: \"21:00\", days: [6, 5, 4, 3, 2, 1, 0], prompt: ファイルの重なり}\n- {name: 確認, every: 1h, prompt: 毎時}\n")
		rs, skipped := a.routines.load()
		if len(rs) != 3 || len(skipped) != 2 || !strings.Contains(skipped[0].Error(), "config.yaml") || !strings.Contains(skipped[1].Error(), "routines.yaml") {
			t.Fatalf("routines=%+v skipped=%v", rs, skipped)
		}
		a.routines.runDue(t.Context(), t.Context())
		a.routines.runDue(t.Context(), t.Context())
		if got := prompts(llm); len(got) != 2 || !strings.Contains(got[0], "夜") || strings.Contains(got[0], "重なり") || !strings.Contains(got[1], "毎時") {
			t.Errorf("ran %q", got)
		}
		st.View(func(s store.State) {
			if len(s.RoutineLast) != 2 || s.RoutineLast["at=21:00 確認"].IsZero() || s.RoutineLast["every=1h0m0s 確認"].IsZero() {
				t.Errorf("last=%v", s.RoutineLast)
			}
		})
	})

	t.Run("skipped reason lists every mistake", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
		a.routines.fixed = []config.Routine{{Name: "a", Every: time.Minute, At: "later", Days: []int{7, -1}}}
		want := `config.yaml: routine "a": name and prompt are required
routine "a": set exactly one of every, at or after_gap
routine "a": every must be at least 5m
routine "a": at must be HH:MM
routine "a": days must be 0 (Sunday) to 6 (Saturday), got 7
routine "a": days must be 0 (Sunday) to 6 (Saturday), got -1`
		rs, skipped := a.routines.load()
		if len(rs) != 0 || len(skipped) != 1 || skipped[0].Error() != want {
			t.Errorf("routines=%+v skipped=%v\nwant %s", rs, skipped, want)
		}
	})
}

func filledLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func FuzzSplitReport(f *testing.F) {
	for _, reply := range []string{"", prompt.NoReport, "報告", "経過\n\n " + prompt.NoReport + " \n", prompt.NoReport + "\n報告\n続き"} {
		f.Add(reply)
	}
	f.Fuzz(func(t *testing.T, reply string) {
		report, unsent := splitReport(reply)
		lines := filledLines(reply)
		quiet := len(lines) > 0 && lines[len(lines)-1] == prompt.NoReport
		if quiet && report != "" || !quiet && unsent != "" {
			t.Errorf("quiet=%v report=%q unsent=%q", quiet, report, unsent)
		}
		want := slices.DeleteFunc(lines, func(line string) bool { return line == prompt.NoReport })
		if got := filledLines(report + unsent); !slices.Equal(got, want) {
			t.Errorf("kept %q of %q", got, reply)
		}
	})
}
