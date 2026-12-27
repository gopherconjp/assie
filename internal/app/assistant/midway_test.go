package assistant

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func dm(id, text string) Msg {
	return Msg{Place: talk.OwnerDM, ID: id, Text: text}
}

func say(t *testing.T, a *Assistant, msgs ...Msg) {
	t.Helper()
	for _, m := range msgs {
		if err := a.Converse(t.Context(), m); err != nil {
			t.Error(err)
		}
	}
}

func working(t *testing.T, runs ...func(a *Assistant, l *claude.Live) (string, error)) (*Assistant, *store.Store, *ChatMock, *RunnerMock) {
	t.Helper()
	llm := &RunnerMock{}
	a, st, chat := newAgent(t, llm)
	n := 0
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		if n == len(runs) {
			t.Errorf("unexpected run: %q", req.Prompt)
			return claude.Result{}, nil
		}
		n++
		if req.Live == nil {
			req.Live = claude.NewLive(time.Minute)
			req.Live.Close()
		}
		text, err := runs[n-1](a, req.Live)
		return claude.Result{Text: text, SessionID: "s"}, err
	}
	return a, st, chat, llm
}

func answers(text string) func(*Assistant, *claude.Live) (string, error) {
	return func(*Assistant, *claude.Live) (string, error) { return text, nil }
}

func finish(l *claude.Live, text string) (string, error) {
	return finishWith(l, text, false)
}

func finishWith(l *claude.Live, text string, more bool) (string, error) {
	l.OnResult(claude.Result{Text: text, SessionID: "s"}, nil, more)
	return text, nil
}

func reply(t *testing.T, a *Assistant, id, text string) error {
	t.Helper()
	_, err := a.answer(t.Context(), from(lastReq(a.agent.llm.(*RunnerMock)), queryOf(query.Reply, query.ReplyArgs{MessageID: id, Text: text})))
	return err
}

func mustReply(t *testing.T, a *Assistant, id, text string) {
	t.Helper()
	if err := reply(t, a, id, text); err != nil {
		t.Errorf("reply to %s: %v", id, err)
	}
}

func replied(chat *ChatMock) []string {
	return pluck(chat.SendCalls(), func(c ChatMockSendCall) string { return c.ReplyTo + ": " + c.Text })
}

func TestAssistant_replyMidway(t *testing.T) {
	t.Parallel()
	t.Run("DM during work is answered before the work ends", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "進み具合は？"), dm("3", "明日の予定は？"))
			l.OnTaken("2")
			l.OnTaken("3")
			mustReply(t, a, "3", "会議です。")
			mustReply(t, a, "2", "半分です。")
			if got := replied(a.chat.(*ChatMock)); !slices.Equal(got, []string{"3: 会議です。", "2: 半分です。"}) {
				t.Errorf("before the work ends: %q", got)
			}
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"3: 会議です。", "2: 半分です。", "1: 直しました。"}) {
			t.Errorf("replied=%q", got)
		}
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("runs=%d", n)
		}
	})

	t.Run("progress of background work is replaced after a reply", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "進み具合は？"))
			l.OnTaken("2")
			mustReply(t, a, "2", "半分です。")
			if _, err := finish(l, "始めました。"); err != nil {
				return "", err
			}
			return finish(l, "終わりました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"2: 半分です。", "1: 終わりました。"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("partly sent reply is not repeated", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"))
			l.OnTaken("2")
			chat := a.chat.(*ChatMock)
			send := chat.SendFunc
			chat.SendFunc = func(context.Context, talk.Place, string, string) error { return ErrPartlySent }
			if err := reply(t, a, "2", "長い返事"); !errors.Is(err, ErrPartlySent) {
				t.Errorf("err=%v", err)
			}
			chat.SendFunc = send
			mustReply(t, a, "2", "長い返事")
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"2: 長い返事", "1: 直しました。"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("reply goes only to DMs handed over", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"))
			l.OnTaken("2")
			for _, id := range []string{"1", "99", ""} {
				if err := reply(t, a, id, "15 時です。"); err == nil {
					t.Errorf("replied to %q", id)
				}
			}
			if err := reply(t, a, "2", " \n"); err == nil {
				t.Error("sent an empty reply")
			}
			q := queryOf(query.Reply, query.ReplyArgs{MessageID: "2", Text: "ほかの作業から"})
			for name, other := range map[string]*turn{
				"no key":  {},
				"channel": a.talks.turns.talk(talk.Channel("c9")),
				"member":  a.talks.turns.talk(talk.Member("c9", "21")),
				"guest":   a.talks.turns.talk(talk.Guest("c9", "99")),
				"routine": a.talks.turns.begin(notTalking, "朝"),
			} {
				if _, err := a.answer(t.Context(), in(other, q)); err == nil {
					t.Errorf("%s: replied from another work", name)
				}
				a.talks.turns.end(other)
			}
			mustReply(t, a, "2", "半分です。")
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if _, err := a.answer(t.Context(), from(lastReq(llm), queryOf(query.Reply, query.ReplyArgs{MessageID: "2", Text: "終わったあと"}))); err == nil {
			t.Error("replied after the work")
		}
		if got := replied(chat); !slices.Equal(got, []string{"2: 半分です。", "1: 直しました。"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("failed reply is reported to the work", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"), dm("3", "B"))
			l.OnTaken("2")
			l.OnTaken("3")
			chat := a.chat.(*ChatMock)
			send := chat.SendFunc
			chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("discord is down") }
			for _, id := range []string{"2", "3"} {
				if err := reply(t, a, id, "はい。"); err == nil || !strings.Contains(err.Error(), "discord is down") {
					t.Errorf("err=%v", err)
				}
			}
			chat.SendFunc = send
			mustReply(t, a, "2", "はい。")
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got[2:], []string{"2: はい。", "1: 直しました。", "3: " + leftUnanswered}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("same reply is sent once", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"))
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() { mustReply(t, a, "2", "調べます。") })
			}
			wg.Go(func() { l.OnTaken("2") })
			wg.Wait()
			mustReply(t, a, "2", "15 時です。")
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"2: 調べます。", "2: 15 時です。", "1: 直しました。"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("rest of the next answer goes to its own DM", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "もう1つ"))
			if _, err := finishWith(l, "直しました。", true); err != nil {
				return "", err
			}
			l.OnTaken("2")
			mustReply(t, a, "2", "はい。")
			return finish(l, "済みました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: はい。", "2: 済みました。"}) {
			t.Errorf("replied=%q", got)
		}
	})
}

func Test_exchange_end(t *testing.T) {
	t.Parallel()
	t.Run("DMs left unanswered are told", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"), dm("3", "B"), dm("4", "C"))
			l.OnTaken("2")
			l.OnTaken("3")
			l.OnTaken("4")
			mustReply(t, a, "3", "B の答え")
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"3: B の答え", "1: 直しました。", "2: " + leftUnanswered, "4: " + leftUnanswered}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("reply during background work is not told as unanswered", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "進み具合は？"))
			l.OnTaken("2")
			if _, err := finish(l, "始めました。"); err != nil {
				return "", err
			}
			mustReply(t, a, "2", "半分です。")
			return "始めました。", nil
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"2: 半分です。", "1: 始めました。"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("DM answered in the next round is not told", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "A"), dm("3", "間際"))
			l.OnTaken("2")
			if _, err := finishWith(l, "直しました。", true); err != nil {
				return "", err
			}
			l.OnTaken("3")
			mustReply(t, a, "3", "B の答え")
			mustReply(t, a, "2", "A の答え")
			return finish(l, "A の答え")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "3: B の答え", "2: A の答え"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("DM at the very end gets its own answer", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct{ byCommand, last string }{
			{"", "済みました。"},
			{"済みました。", "済みました。"},
			{"済みました。", ""},
		} {
			a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
				say(t, a, dm("2", "もう1つ"))
				if _, err := finishWith(l, "直しました。", true); err != nil {
					return "", err
				}
				if got := replied(a.chat.(*ChatMock)); !slices.Equal(got, []string{"1: 直しました。"}) {
					t.Errorf("before the next answer: %q", got)
				}
				l.OnTaken("2")
				if c.byCommand != "" {
					mustReply(t, a, "2", c.byCommand)
				}
				return finish(l, c.last)
			})
			converse(t, a, dm("1", "直して"))
			if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 済みました。"}) {
				t.Errorf("replied=%q", got)
			}
			if n := len(llm.RunCalls()); n != 1 {
				t.Errorf("runs=%d", n)
			}
		}
	})

	t.Run("empty end is reported after a reply", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("2", "進み具合は？"))
			l.OnTaken("2")
			mustReply(t, a, "2", "半分です。")
			return finish(l, "")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"2: 半分です。", "1: （返事が空でした）"}) {
			t.Errorf("replied=%q", got)
		}
	})

	t.Run("work cut after its answer is reported", func(t *testing.T) {
		t.Parallel()
		a, st, chat, _ := working(t, func(_ *Assistant, l *claude.Live) (string, error) {
			if _, err := finish(l, "始めました。"); err != nil {
				return "", err
			}
			return "", errors.New("killed")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); len(got) != 2 || got[0] != "1: 始めました。" || !strings.HasPrefix(got[1], "1: うまく動きませんでした") {
			t.Errorf("replied=%q", got)
		}
		if id, _ := session(st, ""); id != "s" {
			t.Errorf("session=%q", id)
		}
	})

	t.Run("answer is not repeated when the next run never starts", func(t *testing.T) {
		t.Parallel()
		for _, crash := range []error{nil, errors.New("crashed")} {
			a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
				say(t, a, dm("2", "間際"))
				text, _ := finishWith(l, "直しました。", true)
				return text, crash
			}, answers("次の答え"))
			converse(t, a, dm("1", "直して"))
			if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え"}) {
				t.Errorf("replied=%q", got)
			}
		}
	})
}

func Test_exchange_onFinish(t *testing.T) {
	t.Parallel()
	t.Run("answers each DM it was handed", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := working(t, func(_ *Assistant, l *claude.Live) (string, error) {
			if _, err := finish(l, "始めました。"); err != nil {
				return "", err
			}
			return finish(l, "終わりました。")
		}, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, dm("3", "質問"))
			l.OnTaken("3")
			if _, err := finish(l, "答えです。"); err != nil {
				return "", err
			}
			return finish(l, "終わりました。")
		})
		converse(t, a, dm("1", "直して"))
		converse(t, a, dm("2", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 終わりました。", "2: 答えです。", "2: 終わりました。", "3: " + leftUnanswered}) {
			t.Errorf("replied=%q", got)
		}
	})

	for _, first := range []string{"1", "3"} {
		t.Run("answer held for 2 is sent when the work began with "+first, func(t *testing.T) {
			t.Parallel()
			var sent []string
			x := &exchange{
				save: func(string) {},
				send: func(to, text string) error {
					sent = append(sent, to+": "+text)
					return nil
				},
				first: first, origin: "2", held: &outcome{to: "2", text: "答え"},
			}
			x.onFinish(claude.Result{Text: "続き"}, nil, false)
			if !slices.Equal(sent, []string{"2: 答え"}) {
				t.Errorf("sent=%q", sent)
			}
		})
	}
}

func Test_arrivals_add(t *testing.T) {
	t.Parallel()
	var r arrivals
	r.answer("1", "先に答えた")
	r.add("1")
	r.add("2")
	if !slices.Equal(r.waiting, []string{"2"}) {
		t.Errorf("waiting=%q", r.waiting)
	}
}

func Test_exchange_onTake(t *testing.T) {
	t.Parallel()
	a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
		say(t, a, dm("2", "渡った"), dm("3", "渡らない1"), dm("4", "渡らない2"))
		l.OnTaken("2")
		return "", errors.New("crashed")
	}, answers("答え"))
	converse(t, a, dm("1", "直して"))
	runJobs(a)
	if got := replied(chat); len(got) != 3 || !strings.HasPrefix(got[0], "1: うまく動きませんでした") || got[1] != "2: "+leftUnanswered || got[2] != "4: 答え" {
		t.Errorf("replied=%q", got)
	}
	if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "(1) 渡らない1\n(2) 渡らない2") || strings.Contains(p[1], "渡った") {
		t.Errorf("prompts=%q", p)
	}
}

func Test_talks_newOutlet(t *testing.T) {
	t.Parallel()
	a, _, chat := newAgent(t, &RunnerMock{})
	log := logOf(a)
	x := a.talks.newOutlet(t.Context(), talk.OwnerDM)
	if err := x.send("1", "済みました"); err != nil || log.Len() != 0 {
		t.Errorf("err=%v log=%s", err, log)
	}
	closed := errors.New("closed")
	chat.SendFunc = func(context.Context, talk.Place, string, string) error { return closed }
	if err := x.send("1", "済みました"); !errors.Is(err, closed) {
		t.Errorf("err=%v", err)
	}
	hasLog(t, log, "level=ERROR msg=send err=closed")
}

func Test_talks_newExchange(t *testing.T) {
	t.Parallel()
	t.Run("DM after the run waits for the next one", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			l.Close()
			say(t, a, dm("2", "次"))
			return finish(l, "直しました。")
		}, answers("次の答え"))
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え"}) {
			t.Errorf("replied=%q", got)
		}
		if p := prompts(llm); !slices.Equal(p, []string{"直して", "次"}) {
			t.Errorf("prompts=%q", p)
		}
	})

	t.Run("stop during work hands over nothing more", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			ctx, stop := context.WithCancel(t.Context())
			stop()
			if err := a.Converse(ctx, dm("2", "止める間の依頼")); err != nil {
				t.Error(err)
			}
			if pushed := pushedTo(l); pushed != "" {
				t.Errorf("handed over after the stop signal: %s", pushed)
			}
			return finish(l, "直しました。")
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。"}) {
			t.Errorf("replied=%q", got)
		}
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("runs=%d", n)
		}
	})

	t.Run("only owner DMs join the work", func(t *testing.T) {
		t.Parallel()
		var pushed string
		before := event("9", "返信先の発言")
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			say(t, a, Msg{Place: talk.Channel("c9"), ID: "2", Text: "チャンネルの依頼"},
				Msg{Place: talk.OwnerDM, ID: "3", Text: "DM の続き", Files: []string{"a.png"}, ReplyTo: &before})
			if err := a.Enqueue(event("4", "ほかの人の発言")); err != nil {
				t.Error(err)
			}
			pushed = pushedTo(l)
			l.OnTaken("3")
			return finish(l, "直しました。")
		}, func(a *Assistant, _ *claude.Live) (string, error) {
			say(t, a, dm("5", "チャンネルの作業中の DM"))
			return "チャンネルの答え", nil
		}, answers("DM の答え"))
		converse(t, a, dm("1", "直して"))
		for _, want := range []string{"DM の続き", "a.png", "返信先の発言", "external_event", "mcp__assie-dm__reply", "dm は 3"} {
			if !strings.Contains(strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(pushed), want) {
				t.Errorf("missing %q in %s", want, pushed)
			}
		}
		for _, unwanted := range []string{"チャンネルの依頼", "ほかの人の発言"} {
			if strings.Contains(pushed, unwanted) {
				t.Errorf("unwanted %q in %s", unwanted, pushed)
			}
		}
		if got := pluck(reqs(llm), func(r claude.Request) bool { return r.Live != nil }); !slices.Equal(got, []bool{true, false, true}) {
			t.Errorf("live=%v", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"/1", "/3", "c9/2", "/5"}) {
			t.Errorf("sentTo=%q", got)
		}
	})

	t.Run("question answers wait for their turn", func(t *testing.T) {
		t.Parallel()
		a, _, chat, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			pressFirst(t, a)
			if pushed := pushedTo(l); pushed != "" {
				t.Errorf("pushed=%s", pushed)
			}
			return finish(l, "直しました。")
		}, answers("進めました。"))
		askInDM(t, a)
		converse(t, a, dm("1", "直して"))
		if got := sent(chat); !slices.Equal(got, []string{"直しました。", "進めました。"}) {
			t.Errorf("sent=%q", got)
		}
		if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "どのバージョンにしますか") {
			t.Errorf("prompts=%q", p)
		}
	})

	t.Run("reply is allowed only where DMs join", func(t *testing.T) {
		t.Parallel()
		a, _, _, llm := working(t, answers("a"), answers("b"), answers("c"), answers("d"))
		converse(t, a, dm("1", "直して"))
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "2", Text: "直して"})
		a.process.self = ""
		converse(t, a, dm("3", "直して"))
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "4", Text: "直して"})
		got := pluck(reqs(llm), func(r claude.Request) []bool {
			return []bool{r.Live != nil, slices.Contains(r.AllowedTools, "mcp__assie-dm__reply"), strings.Contains(r.MCPConfig, `"dm-mcp"`)}
		})
		if !slices.EqualFunc(got, [][]bool{{true, true, true}, {false, false, false}, {false, false, false}, {false, false, false}}, slices.Equal) {
			t.Errorf("live, allowed=%v", got)
		}
	})

	t.Run("DM does not overtake a waiting answer", func(t *testing.T) {
		t.Parallel()
		a, _, _, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			pressFirst(t, a)
			say(t, a, dm("2", "やっぱりいいえで"))
			return finish(l, "直しました。")
		}, answers("やめました。"))
		askInDM(t, a)
		converse(t, a, dm("1", "直して"))
		if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "どのバージョンにしますか") || !strings.Contains(p[1], "(2) やっぱりいいえで") {
			t.Errorf("prompts=%q", p)
		}
	})

	t.Run("DM after a switch waits for the next run", func(t *testing.T) {
		t.Parallel()
		a, _, _, llm := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			if err := a.settings.saveSetting(settingMode, "default"); err != nil {
				t.Error(err)
			}
			say(t, a, dm("2", "次"))
			if pushed := pushedTo(l); pushed != "" {
				t.Errorf("joined the work of the old setting: %s", pushed)
			}
			return finish(l, "直しました。")
		}, answers("次の答え"))
		converse(t, a, dm("1", "直して"))
		if got := reqs(llm); len(got) != 2 || got[1].Prompt != "次" || got[1].PermissionMode != "default" {
			t.Errorf("reqs=%+v", got)
		}
	})
}

func pushedTo(l *claude.Live) string {
	l.Close()
	b, err := io.ReadAll(l)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func pressFirst(t *testing.T, a *Assistant) {
	t.Helper()
	q := questions(a.st)[0]
	if err := a.Answer(t.Context(), "owner", q.ID, q.MessageID, 0); err != nil {
		t.Error(err)
	}
}

//nolint:paralleltest
func TestE2EDMDuringWorkIsAnswered(t *testing.T) {
	if os.Getenv("ASSIE_E2E") == "" {
		t.Skip("ASSIE_E2E=1 で動く")
	}
	for _, model := range []string{"haiku", "opus"} {
		t.Run(model, func(t *testing.T) { answerDuringRealWork(t, model) })
	}
}

func answerDuringRealWork(t *testing.T, model string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	self := filepath.Join(dir, "assie")
	if out, buildErr := exec.CommandContext(t.Context(), "go", "build", "-o", self, "../../..").CombinedOutput(); buildErr != nil {
		t.Fatalf("%v: %s", buildErr, out)
	}
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\nexec claude \"$@\" --setting-sources '' --strict-mcp-config --tools Bash\n"
	if err = os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a, _, chat := newAgent(t, claude.CLI{Bin: bin})
	a.process.self, a.cfg.StateDir = self, dir
	a.cfg.Claude.AskPermission = new(false)
	a.cfg.Claude.AgentModel, a.cfg.Claude.AllowedTools = model, []string{"Bash(sleep *)", "Bash(date)", "Bash(uname)"}
	a.settings.permissions.allowed = a.cfg.Claude.AllowedTools
	ln, err := socket.Listen(t.Context(), a.cfg.QuerySocket())
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = a.ServeQueries(t.Context(), ln) }()
	say(t, a, dm("101", "sleep 6 を実行し、終わったら別々の呼び出しで date、uname、sleep 3 を順に実行して、最後に「作業完了」とだけ返事して。どれも前景で。"))
	time.AfterFunc(5*time.Second, func() {
		say(t, a, dm("102", "日本の首都はどこ？ 今の作業の進み具合も教えて。返事の 1 行目は「#118 への返事」、2 行目は「東京　です」のように全角スペースを入れて。"))
	})
	runJobs(a)
	got := replied(chat)
	if len(got) != 2 || !strings.HasPrefix(got[0], "102: ") || !strings.Contains(got[0], "東京") || !strings.HasPrefix(got[1], "101: ") || !strings.Contains(got[1], "作業完了") {
		t.Errorf("replied=%q", got)
	}
}
