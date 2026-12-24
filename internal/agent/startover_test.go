package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

func failure(cause claude.Cause, acted bool) error {
	return claude.Failure{Cause: cause, Acted: acted, Err: errors.New("秘密のパス")}
}

func failsWhileResuming(err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if req.Resume != "" {
			return claude.Result{}, err
		}
		return claude.Result{Text: "答え", SessionID: "new"}, nil
	}}
}

func everyPlace() map[string]Msg {
	return map[string]Msg{
		"":            dm("m", "調べて"),
		"c9":          {Dest: ChannelDest("c9"), ID: "m", Text: "調べて"},
		"c9/21":       fromMember("m", "調べて"),
		"c9/guest/99": fromGuest("m", "調べて"),
	}
}

func resumed(llm *RunnerMock) []string {
	return pluck(reqs(llm), func(r claude.Request) string { return r.Resume })
}

func TestBrokenConversationIsAskedAgainInANewOne(t *testing.T) {
	for key, m := range everyPlace() {
		llm := failsWhileResuming(failure(claude.CauseConversation, false))
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) {
			s.Sessions[key], s.Sessions["other"], s.Handoffs[key] = "old", "kept", "前の引き継ぎ"
		})
		talk(t, a, m)
		talk(t, a, m)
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
}

func TestAnswerSaysOnceThatTheConversationIsNew(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if req.Resume == "old" {
			return claude.Result{}, failure(claude.CauseConversation, false)
		}
		return claude.Result{Text: "答え", SessionID: "new"}, nil
	}}
	a, st, chat := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	talk(t, a, dm("1", "調べて"))
	talk(t, a, dm("2", "続けて"))
	if got := sent(chat); !slices.Equal(got, []string{"答え\n\n" + startedOver, "答え"}) {
		t.Errorf("sent=%q", got)
	}
	if got := resumed(llm); !slices.Equal(got, []string{"old", "", "new"}) {
		t.Errorf("resumed=%q", got)
	}
}

func TestBrokenConversationIsAskedAgainOnlyOnce(t *testing.T) {
	llm := replies(claude.Result{}, failure(claude.CauseConversation, false))
	a, st, chat := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	talk(t, a, dm("m", "調べて"))
	if got := resumed(llm); !slices.Equal(got, []string{"old", ""}) {
		t.Errorf("resumed=%q", got)
	}
	if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], nextIsNew) {
		t.Errorf("sent=%q", got)
	}
	if id, _ := session(st, ""); id != "" {
		t.Errorf("session=%q", id)
	}
}

func TestBrokenConversationIsNotAskedAgainAfterItActed(t *testing.T) {
	for key, m := range everyPlace() {
		llm := failsWhileResuming(failure(claude.CauseConversation, true))
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[key], s.Handoffs[key] = "old", "前の引き継ぎ" })
		talk(t, a, m)
		if got := resumed(llm); !slices.Equal(got, []string{"old"}) {
			t.Errorf("%s: resumed=%q", key, got)
		}
		if got := sent(chat); !strings.Contains(got[0], "うまく動きませんでした") || !strings.Contains(got[0], nextIsNew) {
			t.Errorf("%s: sent=%q", key, got)
		}
		talk(t, a, m)
		if got := lastReq(llm); got.Resume != "" || !strings.Contains(got.Prompt, lostNote) {
			t.Errorf("%s: req=%+v", key, got)
		}
		if got := sent(chat); got[len(got)-1] != "答え\n\n"+startedOver {
			t.Errorf("%s: sent=%q", key, got)
		}
	}
}

func TestFailuresElsewhereNeverDropTheConversation(t *testing.T) {
	for key, m := range everyPlace() {
		for _, err := range []error{failure(claude.CauseElsewhere, false), failure(claude.CauseElsewhere, true), errors.New("準備に失敗")} {
			llm := failsWhileResuming(err)
			a, st, chat := newAgent(t, llm)
			update(t, st, func(s *store.State) { s.Sessions[key] = "old" })
			const times = 2 * maxUnknownFailures
			for range times {
				talk(t, a, m)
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
}

func TestRepeatedUnknownFailuresStartOver(t *testing.T) {
	for key, m := range everyPlace() {
		llm := failsWhileResuming(failure(claude.CauseUnknown, false))
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[key] = "old" })
		talk(t, a, m)
		a, st = restart(t, a, chat)
		if id, _ := session(st, key); id != "old" || !strings.Contains(sent(chat)[0], nextContinues) {
			t.Errorf("%s: session=%q sent=%q", key, id, sent(chat))
		}
		talk(t, a, m)
		talk(t, a, m)
		if got := resumed(llm); !slices.Equal(got, []string{"old", "old", ""}) {
			t.Errorf("%s: resumed=%q", key, got)
		}
		if got := sent(chat); got[len(got)-1] != "答え\n\n"+startedOver {
			t.Errorf("%s: sent=%q", key, got)
		}
	}
}

func TestAnAnswerForgetsEarlierUnknownFailures(t *testing.T) {
	fails := true
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if fails = !fails; fails {
			return claude.Result{Text: "答え", SessionID: req.Resume}, nil
		}
		return claude.Result{}, failure(claude.CauseUnknown, false)
	}}
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	for range 3 * maxUnknownFailures {
		talk(t, a, dm("m", "調べて"))
	}
	if id, _ := session(st, ""); id != "old" {
		t.Errorf("session=%q", id)
	}
}

func TestFailedAnswerIsNotHandedOff(t *testing.T) {
	llm := replies(claude.Result{SessionID: "new", ContextUsed: 1}, failure(claude.CauseElsewhere, false))
	a, _, chat := newAgent(t, llm)
	chat.AckFunc = func(context.Context, Dest, string) error { return errors.New("no permission") }
	talk(t, a, dm("m", "調べて"))
	if got := sent(chat); len(got) != 1 || !strings.HasSuffix(got[0], ": 秘密のパス") || len(llm.RunCalls()) != 1 {
		t.Errorf("sent=%q runs=%d", got, len(llm.RunCalls()))
	}
}

func TestOnlyTheOwnerHearsWhyAMemberGotNoAnswer(t *testing.T) {
	a, _, chat := newAgent(t, replies(claude.Result{}, failure(claude.CauseElsewhere, false)))
	talk(t, a, fromMember("m", "調べて"))
	if got := sent(chat); len(got) != 2 || strings.Contains(got[0], "秘密") || !strings.Contains(got[1], "秘密のパス") {
		t.Errorf("sent=%q", got)
	}
	if got := sentTo(chat); !slices.Equal(got, []string{"c9/m", "/"}) {
		t.Errorf("sentTo=%q", got)
	}
}

func TestDMNotTakenByABrokenConversationIsAnsweredOnce(t *testing.T) {
	a, st, chat, llm := working(t, func(a *Agent, _ *claude.Live) (string, error) {
		say(t, a, dm("2", "渡らない"))
		return "", failure(claude.CauseConversation, false)
	}, answers("1 の答え"), answers("2 の答え"))
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 1 の答え\n\n" + startedOver, "2: 2 の答え"}) {
		t.Errorf("replied=%q", got)
	}
	if got := resumed(llm); !slices.Equal(got, []string{"old", "", "s"}) {
		t.Errorf("resumed=%q", got)
	}
}

func TestConversationThatBreaksBeforeTheNextDMIsDropped(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "間際"))
		if _, err := finishWith(l, "直しました。", true); err != nil {
			return "", err
		}
		return "", failure(claude.CauseConversation, true)
	}, answers("次の答え"))
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え\n\n" + startedOver}) {
		t.Errorf("replied=%q", got)
	}
	if got := resumed(llm); !slices.Equal(got, []string{"", ""}) {
		t.Errorf("resumed=%q", got)
	}
}

func TestTypedOldCommandsAreRequests(t *testing.T) {
	llm := replies(claude.Result{Text: "答え", SessionID: "s"}, nil)
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "s" })
	for _, text := range []string{"!reset", "!reflect"} {
		talk(t, a, dm("m", text))
	}
	if got := resumed(llm); !slices.Equal(got, []string{"s", "s"}) || a.shouldReflect() {
		t.Errorf("resumed=%q", got)
	}
}

func TestNewConversationWithoutAHandoffKnowsWorkMayBeDone(t *testing.T) {
	llm := failsWhileResuming(failure(claude.CauseConversation, true))
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	talk(t, a, dm("1", "Issue を作って"))
	talk(t, a, dm("2", "Issue を作って"))
	if p := prompts(llm); strings.Contains(p[0], lostNote) || !strings.Contains(p[1], lostNote) {
		t.Errorf("prompts=%q", p)
	}
}

func TestOneUnknownFailureIsCountedOnce(t *testing.T) {
	a, st, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "渡らない"))
		err := failure(claude.CauseUnknown, false)
		l.OnResult(claude.Result{}, err, true)
		return "", err
	}, answers("答え"))
	update(t, st, func(s *store.State) { s.Sessions[""] = "old" })
	talk(t, a, dm("1", "直して"))
	if got := resumed(llm); !slices.Equal(got, []string{"old", "old"}) {
		t.Errorf("resumed=%q", got)
	}
	if got := replied(chat); len(got) != 2 || got[1] != "2: 答え" {
		t.Errorf("replied=%q", got)
	}
}

func TestFirstAnswerSaysThatTheConversationIsNew(t *testing.T) {
	cases := []struct {
		name string
		run  func(*Agent, *claude.Live) (string, error)
		want []string
	}{
		{"cut after the answer", func(_ *Agent, l *claude.Live) (string, error) {
			_, _ = finish(l, "答え")
			return "", failure(claude.CauseElsewhere, true)
		}, []string{"1: 答え\n\n" + startedOver, "1: うまく動きませんでした（" + nextContinues + "）: 秘密のパス"}},
		{"replaced by background work", func(_ *Agent, l *claude.Live) (string, error) {
			_, _ = finish(l, "始めました。")
			return finish(l, "終わりました。")
		}, []string{"1: 終わりました。\n\n" + startedOver}},
		{"another DM follows", func(a *Agent, l *claude.Live) (string, error) {
			say(t, a, dm("2", "次"))
			_, _ = finishWith(l, "答え", true)
			l.OnTaken("2")
			return finish(l, "次の答え")
		}, []string{"1: 答え\n\n" + startedOver, "2: 次の答え"}},
	}
	for _, c := range cases {
		a, st, chat, _ := working(t, c.run)
		update(t, st, func(s *store.State) { s.Lost[""] = true })
		talk(t, a, dm("1", "調べて"))
		if got := replied(chat); !slices.Equal(got, c.want) {
			t.Errorf("%s: replied=%q", c.name, got)
		}
		if savedState(t, a).Lost[""] {
			t.Errorf("%s: the next answer would say it again", c.name)
		}
	}
}

func TestUnsentNoticeIsSaidWithTheNextAnswer(t *testing.T) {
	a, st, chat := newAgent(t, replies(claude.Result{Text: "答え", SessionID: "s"}, nil))
	update(t, st, func(s *store.State) { s.Lost[""] = true })
	chat.SendFunc = func(context.Context, Dest, string, string) error { return errors.New("refused") }
	talk(t, a, dm("1", "調べて"))
	chat.SendFunc = func(context.Context, Dest, string, string) error { return nil }
	talk(t, a, dm("2", "調べて"))
	talk(t, a, dm("3", "調べて"))
	if got := sent(chat); got[1] != "答え\n\n"+startedOver || got[2] != "答え" {
		t.Errorf("sent=%q", got)
	}
}
