package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func failure(cause ai.Cause, acted bool) error {
	return ai.RunError{Cause: cause, Acted: acted, Err: errors.New("秘密のパス")}
}

func failsWhileResuming(err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(_ context.Context, req ai.Request) (ai.Result, error) {
		if req.Resume != "" {
			return ai.Result{}, err
		}
		return ai.Result{Text: "答え", SessionID: "new"}, nil
	}}
}

func everyPlace() map[string]Msg {
	return map[string]Msg{"": dm("m", "調べて"), "c9": {Place: talk.Channel("c9"), ID: "m", Text: "調べて"}, "c9/21": fromMember("m", "調べて"), "c9/guest/99": fromGuest("m", "調べて")}
}

func resumed(llm *RunnerMock) []string {
	return pluck(reqs(llm), func(r ai.Request) string { return r.Resume })
}

func Test_talks_dropIfBroken(t *testing.T) {
	t.Parallel()
	t.Run("broken conversation is asked again in a new one", func(t *testing.T) {
		t.Parallel()
		for key, m := range everyPlace() {
			llm := failsWhileResuming(failure(ai.CauseConversation, false))
			a, st, chat := newAgent(t, llm)
			update(t, st, func(s *store.State) {
				s.Sessions[key], s.Sessions["other"], s.Handoffs[key] = "old", "kept", "前の引き継ぎ"
			})
			converse(t, a, m)
			converse(t, a, m)
			if got := resumed(llm); !slices.Equal(got[:2], []string{"old", ""}) {
				t.Errorf("%s: resumed=%q", key, got)
			}
			p := prompts(llm)
			if strings.Contains(p[0], "前の引き継ぎ") || !strings.Contains(p[1], "前の引き継ぎ") || !strings.Contains(p[1], lostNote) || !strings.Contains(p[1], "調べて") {
				t.Errorf("%s: prompts=%q", key, p)
			}
			if got := sent(chat); got[0] != "答え\n\n"+startedOver {
				t.Errorf("%s: sent=%q", key, got)
			}
			if id, _ := session(st, "other"); id != "kept" {
				t.Errorf("%s: another conversation was dropped", key)
			}
		}
	})

	t.Run("broken conversation is asked again only once", func(t *testing.T) {
		t.Parallel()
		llm := replies(ai.Result{}, failure(ai.CauseConversation, false))
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
		converse(t, a, dm("m", "調べて"))
		if got := resumed(llm); !slices.Equal(got, []string{"old", ""}) {
			t.Errorf("resumed=%q", got)
		}
		if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], nextIsNew) {
			t.Errorf("sent=%q", got)
		}
		if id, _ := session(st, ""); id != "" {
			t.Errorf("session=%q", id)
		}
	})

	t.Run("broken conversation is not asked again after it acted", func(t *testing.T) {
		t.Parallel()
		for key, m := range everyPlace() {
			llm := failsWhileResuming(failure(ai.CauseConversation, true))
			a, st, chat := newAgent(t, llm)
			update(t, st, func(s *store.State) { s.Sessions[key], s.Handoffs[key] = "old", "前の引き継ぎ" })
			converse(t, a, m)
			if got := resumed(llm); !slices.Equal(got, []string{"old"}) {
				t.Errorf("%s: resumed=%q", key, got)
			}
			if got := sent(chat); !strings.Contains(got[0], "うまく動きませんでした") || !strings.Contains(got[0], nextIsNew) {
				t.Errorf("%s: sent=%q", key, got)
			}
			converse(t, a, m)
			if got := lastReq(llm); got.Resume != "" || !strings.Contains(got.Prompt, lostNote) {
				t.Errorf("%s: req=%+v", key, got)
			}
			if got := sent(chat); got[len(got)-1] != "答え\n\n"+startedOver {
				t.Errorf("%s: sent=%q", key, got)
			}
		}
	})

	t.Run("failures elsewhere never drop the conversation", func(t *testing.T) {
		t.Parallel()
		for key, m := range everyPlace() {
			for _, err := range []error{failure(ai.CauseElsewhere, false), failure(ai.CauseElsewhere, true), errors.New("準備に失敗")} {
				llm := failsWhileResuming(err)
				a, st, chat := newAgent(t, llm)
				update(t, st, func(s *store.State) { s.Sessions[key] = "old" })
				const times = 2 * maxUnknownFailures
				for range times {
					converse(t, a, m)
				}
				if got := resumed(llm); !slices.Equal(got, slices.Repeat([]string{"old"}, times)) {
					t.Errorf("%s: resumed=%q", key, got)
				}
				if id, _ := session(st, key); id != "old" {
					t.Errorf("%s: session=%q", key, id)
				}
				if got := sent(chat); !strings.Contains(got[0], nextContinues) {
					t.Errorf("%s: sent=%q", key, got)
				}
			}
		}
	})

	t.Run("repeated unknown failures start over", func(t *testing.T) {
		t.Parallel()
		for key, m := range everyPlace() {
			llm := failsWhileResuming(failure(ai.CauseUnknown, false))
			a, st, chat := newAgent(t, llm)
			update(t, st, func(s *store.State) { s.Sessions[key] = "old" })
			converse(t, a, m)
			a, st = restart(t, a, chat)
			if id, _ := session(st, key); id != "old" || !strings.Contains(sent(chat)[0], nextContinues) {
				t.Errorf("%s: session=%q sent=%q", key, id, sent(chat))
			}
			converse(t, a, m)
			converse(t, a, m)
			if got := resumed(llm); !slices.Equal(got, []string{"old", "old", ""}) {
				t.Errorf("%s: resumed=%q", key, got)
			}
			if got := sent(chat); got[len(got)-1] != "答え\n\n"+startedOver {
				t.Errorf("%s: sent=%q", key, got)
			}
		}
	})

	t.Run("broken conversation is dropped even after an unknown failure", func(t *testing.T) {
		t.Parallel()
		llm := failsWhileResuming(failure(ai.CauseConversation, true))
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[""], s.Failures[""] = "old", maxUnknownFailures-1 })
		converse(t, a, dm("1", "調べて"))
		converse(t, a, dm("2", "調べて"))
		if got := resumed(llm); !slices.Equal(got, []string{"old", ""}) {
			t.Errorf("resumed=%q", got)
		}
	})

	t.Run("failed first request leaves nothing to forget", func(t *testing.T) {
		t.Parallel()
		for _, cause := range []ai.Cause{ai.CauseConversation, ai.CauseUnknown} {
			failing := true
			llm := &RunnerMock{RunFunc: func(context.Context, ai.Request) (ai.Result, error) {
				if failing {
					return ai.Result{}, failure(cause, false)
				}
				return ai.Result{Text: "答え", SessionID: "new"}, nil
			}}
			a, st, chat := newAgent(t, llm)
			for range maxUnknownFailures {
				converse(t, a, dm("1", "調べて"))
			}
			if s := savedState(t, a); s.Failures[""] != 0 || s.Lost[""] {
				t.Errorf("%d: failures=%v lost=%v", cause, s.Failures, s.Lost)
			}
			failing = false
			converse(t, a, dm("2", "調べて"))
			if got := sent(chat); got[len(got)-1] != "答え" {
				t.Errorf("%d: there was no earlier conversation: %q", cause, got)
			}
			if id, _ := session(st, ""); id != "new" {
				t.Errorf("%d: session=%q", cause, id)
			}
		}
	})

	t.Run("an answer forgets earlier unknown failures", func(t *testing.T) {
		t.Parallel()
		fails := true
		llm := &RunnerMock{RunFunc: func(_ context.Context, req ai.Request) (ai.Result, error) {
			if fails = !fails; fails {
				return ai.Result{Text: "答え", SessionID: req.Resume}, nil
			}
			return ai.Result{}, failure(ai.CauseUnknown, false)
		}}
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
		for range 3 * maxUnknownFailures {
			converse(t, a, dm("m", "調べて"))
		}
		if id, _ := session(st, ""); id != "old" {
			t.Errorf("session=%q", id)
		}
	})

	t.Run("failed answer is not handed off", func(t *testing.T) {
		t.Parallel()
		llm := replies(ai.Result{SessionID: "new", ContextUsed: 1}, failure(ai.CauseElsewhere, false))
		a, _, chat := newAgent(t, llm)
		chat.AckFunc = func(context.Context, talk.Place, string) error { return errors.New("no permission") }
		converse(t, a, dm("m", "調べて"))
		if got := sent(chat); len(got) != 1 || !strings.HasSuffix(got[0], ": 秘密のパス") || len(llm.RunCalls()) != 1 {
			t.Errorf("sent=%q runs=%d", got, len(llm.RunCalls()))
		}
	})

	t.Run("DM not taken by a broken conversation is answered once", func(t *testing.T) {
		t.Parallel()
		a, st, chat, llm := working(t, func(a *Assistant, _ *ai.Live) (string, error) {
			say(t, a, dm("2", "渡らない"))
			return "", failure(ai.CauseConversation, false)
		}, answers("1 の答え"), answers("2 の答え"))
		update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 1 の答え\n\n" + startedOver, "2: 2 の答え"}) {
			t.Errorf("replied=%q", got)
		}
		if got := resumed(llm); !slices.Equal(got, []string{"old", "", "s"}) {
			t.Errorf("resumed=%q", got)
		}
	})

	t.Run("conversation that breaks before the next DM is dropped", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *ai.Live) (string, error) {
			say(t, a, dm("2", "間際"))
			if _, err := finishWith(l, "直しました。", true); err != nil {
				return "", err
			}
			return "", failure(ai.CauseConversation, true)
		}, answers("次の答え"))
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え\n\n" + startedOver}) {
			t.Errorf("replied=%q", got)
		}
		if got := resumed(llm); !slices.Equal(got, []string{"", ""}) {
			t.Errorf("resumed=%q", got)
		}
	})

	t.Run("one unknown failure is counted once", func(t *testing.T) {
		t.Parallel()
		a, st, chat, llm := working(t, func(a *Assistant, l *ai.Live) (string, error) {
			say(t, a, dm("2", "渡らない"))
			err := failure(ai.CauseUnknown, false)
			l.OnResult(ai.Result{}, err, true)
			return "", err
		}, answers("答え"))
		update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
		converse(t, a, dm("1", "直して"))
		if got := resumed(llm); !slices.Equal(got, []string{"old", "old"}) {
			t.Errorf("resumed=%q", got)
		}
		if got := replied(chat); len(got) != 2 || got[1] != "2: 答え" {
			t.Errorf("replied=%q", got)
		}
	})
}

func Test_talks_forgetLost(t *testing.T) {
	t.Parallel()
	t.Run("answer says once that the conversation is new", func(t *testing.T) {
		t.Parallel()
		a, st, chat, llm := working(t, func(*Assistant, *ai.Live) (string, error) {
			return "", failure(ai.CauseConversation, false)
		}, answers("答え"), answers("答え"))
		update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
		converse(t, a, dm("1", "調べて"))
		converse(t, a, dm("2", "続けて"))
		if got := sent(chat); !slices.Equal(got, []string{"答え\n\n" + startedOver, "答え"}) {
			t.Errorf("sent=%q", got)
		}
		if got := resumed(llm); !slices.Equal(got, []string{"old", "", "s"}) {
			t.Errorf("resumed=%q", got)
		}
	})

	t.Run("first answer says that the conversation is new", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			run  func(*Assistant, *ai.Live) (string, error)
			want []string
		}{
			{"cut after the answer", func(_ *Assistant, l *ai.Live) (string, error) {
				_, _ = finish(l, "答え")
				return "", failure(ai.CauseElsewhere, true)
			}, []string{"1: 答え\n\n" + startedOver, "1: うまく動きませんでした（" + nextContinues + "）: 秘密のパス"}},
			{"replaced by background work", func(_ *Assistant, l *ai.Live) (string, error) {
				_, _ = finish(l, "始めました。")
				return finish(l, "終わりました。")
			}, []string{"1: 終わりました。\n\n" + startedOver}},
			{"another DM follows", func(a *Assistant, l *ai.Live) (string, error) {
				say(t, a, dm("2", "次"))
				_, _ = finishWith(l, "答え", true)
				l.OnTaken("2")
				return finish(l, "次の答え")
			}, []string{"1: 答え\n\n" + startedOver, "2: 次の答え"}},
		}
		for _, c := range cases {
			a, st, chat, _ := working(t, c.run)
			update(t, st, func(s *store.State) { s.Lost[""] = true })
			converse(t, a, dm("1", "調べて"))
			if got := replied(chat); !slices.Equal(got, c.want) {
				t.Errorf("%s: replied=%q", c.name, got)
			}
			if savedState(t, a).Lost[""] {
				t.Errorf("%s: the next answer would say it again", c.name)
			}
		}
	})

	t.Run("unsent notice is said with the next answer", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, replies(ai.Result{Text: "答え", SessionID: "s"}, nil))
		update(t, st, func(s *store.State) { s.Lost[""] = true })
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("refused") }
		converse(t, a, dm("1", "調べて"))
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return nil }
		converse(t, a, dm("2", "調べて"))
		converse(t, a, dm("3", "調べて"))
		if got := sent(chat); got[1] != "答え\n\n"+startedOver || got[2] != "答え" {
			t.Errorf("sent=%q", got)
		}
	})
}

func Test_lostConversation(t *testing.T) {
	t.Parallel()
	llm := failsWhileResuming(failure(ai.CauseConversation, true))
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	converse(t, a, dm("1", "Issue を作って"))
	converse(t, a, dm("2", "Issue を作って"))
	if p := prompts(llm); strings.Contains(p[0], lostNote) || !strings.Contains(p[1], lostNote) {
		t.Errorf("prompts=%q", p)
	}
}
