package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func afterGap(d time.Duration) config.Routine {
	return config.Routine{Name: "復帰", AfterGap: d, Prompt: "続きを確かめる"}
}

func stretch(from, until time.Time) string {
	return prompt.LocalTime(from) + " から " + prompt.LocalTime(until) + " まで"
}

func TestAssistant_MarkBehind(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, st, _ := newAgent(t, llm)
		a.routines.Fixed = []config.Routine{afterGap(30 * time.Minute)}
		update(t, st, func(s *store.State) { s.AliveAt = time.Now().Add(-time.Hour) })
		a.MarkCaughtUp()
		a.MarkBehind()
		defer running(t.Context(), a)()
		for _, want := range []int{0, 1} {
			time.Sleep(20 * time.Minute)
			synctest.Wait()
			if n := len(llm.RunCalls()); n != want {
				t.Errorf("ran %d times, want %d", n, want)
			}
			a.MarkCaughtUp()
		}
	})
}

func TestAssistant_MarkCaughtUp(t *testing.T) {
	t.Parallel()

	t.Run("long routine is not a gap", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := slowRoutine(time.Hour)
			a, st, _ := newAgent(t, llm)
			a.MarkCaughtUp()
			a.agent.cfg.Timeout = 2 * time.Hour
			a.routines.Fixed = []config.Routine{{Name: "monitor", Every: 24 * time.Hour, Prompt: "p"}, afterGap(5 * time.Minute)}
			stop := running(t.Context(), a)
			time.Sleep(90 * time.Minute)
			stop()
			if n := len(llm.RunCalls()); n != 1 {
				t.Errorf("runs=%d", n)
			}
			st.View(func(s store.State) {
				if len(s.Gaps) != 0 {
					t.Errorf("gaps=%v", s.Gaps)
				}
			})
		})
	})

	t.Run("routine that outlasts the stop is not a gap", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, _ := newAgent(t, slowRoutine(time.Hour+30*time.Second))
			a.agent.cfg.Timeout = 2 * time.Hour
			a.routines.Fixed = []config.Routine{{Name: "monitor", Every: 24 * time.Hour, Prompt: "p"}}
			stop := running(t.Context(), a)
			time.Sleep(time.Minute + time.Second)
			stop()
			st.View(func(s store.State) {
				if !s.AliveAt.Equal(time.Now()) || len(s.Gaps) != 0 {
					t.Errorf("alive=%v now=%v gaps=%v", s.AliveAt, time.Now(), s.Gaps)
				}
			})
		})
	})

	t.Run("after gap runs after a restart", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: prompt.NoReport}, nil)
			a, _, chat := newAgent(t, llm)
			a.routines.Fixed = []config.Routine{afterGap(30 * time.Minute)}
			running(t.Context(), a)()
			from := time.Now()
			time.Sleep(8 * time.Hour)
			b, _ := restart(t, a, chat)
			b.process.keepCheckouts = func(context.Context, string) ([]string, error) { return nil, nil }
			b.MarkCaughtUp()
			stop := running(t.Context(), b)
			until := time.Now()
			time.Sleep(time.Hour)
			stop()
			if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], stretch(from, until)) {
				t.Errorf("prompts=%q", got)
			}
		})
	})

	t.Run("swap is not a gap and keeps an earlier one", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: prompt.NoReport}, nil)
			a, _, chat := newAgent(t, llm)
			a.routines.Fixed = []config.Routine{afterGap(30 * time.Minute)}
			running(t.Context(), a)()
			from := time.Now()
			time.Sleep(8 * time.Hour)
			next := func() (*Assistant, *store.Store) {
				b, st := restart(t, a, chat)
				b.process.keepCheckouts = func(context.Context, string) ([]string, error) { return nil, nil }
				b.MarkCaughtUp()
				return b, st
			}
			old, _ := next()
			until := time.Now()
			left := make(chan struct{})
			ctx, stop := context.WithCancel(t.Context())
			wait := running(ctx, old)
			time.Sleep(4 * time.Minute)
			old.LeaveWhenIdle(func() { close(left); stop() })
			<-left
			wait()
			time.Sleep(10 * time.Second)
			b, st := next()
			end := running(t.Context(), b)
			time.Sleep(time.Hour)
			end()
			if got := prompts(llm); len(got) != 1 || strings.Count(got[0], stretch(from, until)) != 1 || strings.Count(got[0], " から ") != 1 {
				t.Errorf("prompts=%q", got)
			}
			st.View(func(s store.State) {
				if len(s.Gaps) != 0 || len(s.OwedGaps) != 0 {
					t.Errorf("gaps=%v owed=%v", s.Gaps, s.OwedGaps)
				}
			})
		})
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
			a.routines.run(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"}, nil)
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
			a.routines.run(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"}, nil)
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
			a.routines.Fixed = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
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
		a.routines.run(t.Context(), r, nil)
		if got := chat.SendCalls(); len(got) != 1 || got[0].ReplyTo != "" || log.Len() != 0 {
			t.Errorf("sent=%+v log=%s", got, log)
		}
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.routines.run(t.Context(), r, nil)
		hasLog(t, log, `level=ERROR msg="routine send" name=mail err=closed`)
	})

	t.Run("conversation does not wait for a routine", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, slowRoutine(10*time.Minute))
			a.agent.cfg.Timeout = 20 * time.Minute
			a.routines.Fixed = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
			stop := running(t.Context(), a)
			time.Sleep(time.Minute + time.Second)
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

	t.Run("tells the gaps", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, _ := newAgent(t, llm)
		from := time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local)
		a.routines.run(t.Context(), config.Routine{Name: "復帰", Prompt: "p"}, []store.Gap{{From: from, Until: from.Add(time.Hour)}})
		if got := lastReq(llm).Prompt; !strings.Contains(got, stretch(from, from.Add(time.Hour))) {
			t.Errorf("prompt=%q", got)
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
