package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

func dm(id, text string) Msg {
	return Msg{Dest: OwnerDM, ID: id, Text: text}
}

func say(t *testing.T, a *Agent, msgs ...Msg) {
	t.Helper()
	for _, m := range msgs {
		if err := a.Converse(t.Context(), m); err != nil {
			t.Error(err)
		}
	}
}

func working(t *testing.T, runs ...func(a *Agent, l *claude.Live) (string, error)) (*Agent, *store.Store, *ChatMock, *RunnerMock) {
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

func answers(text string) func(*Agent, *claude.Live) (string, error) {
	return func(*Agent, *claude.Live) (string, error) { return text, nil }
}

func finish(l *claude.Live, text string) (string, error) {
	return finishWith(l, text, false)
}

func finishWith(l *claude.Live, text string, more bool) (string, error) {
	l.OnResult(claude.Result{Text: text, SessionID: "s"}, nil, more)
	return text, nil
}

func replied(chat *ChatMock) []string {
	return pluck(chat.SendCalls(), func(c ChatMockSendCall) string { return c.ReplyTo + ": " + c.Text })
}

func TestDMDuringWorkIsAnsweredBeforeTheWorkEnds(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "進み具合は？"), dm("3", "明日の予定は？"))
		l.OnTaken("2")
		l.OnTaken("3")
		l.OnText("調べています。")
		l.OnText(`<reply dm="3">会議です。</reply>` + "\n続けます。")
		l.OnText(`<reply dm="2">半分です。</reply>`)
		if got := replied(a.chat.(*ChatMock)); !slices.Equal(got, []string{"3: 会議です。", "2: 半分です。"}) {
			t.Errorf("before the work ends: %q", got)
		}
		return finish(l, `<reply dm="2">半分です。</reply>`+"\n\n直しました。")
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"3: 会議です。", "2: 半分です。", "1: 直しました。"}) {
		t.Errorf("replied=%q", got)
	}
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("runs=%d", n)
	}
}

func TestUnmarkedAnswerGoesToTheNewestDM(t *testing.T) {
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "A"), dm("3", "B"))
		l.OnTaken("2")
		l.OnTaken("3")
		l.OnText("調べています。")
		return finish(l, "まとめて答えます。")
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"3: まとめて答えます。"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestAnswerOnlyInsideTheMarkIsNotReportedAsEmpty(t *testing.T) {
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "やめて"))
		l.OnTaken("2")
		l.OnText(`<reply dm="2">やめました。</reply>`)
		return finish(l, `<reply dm="2">やめました。</reply>`)
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"2: やめました。"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestDMAtTheVeryEndGetsItsOwnAnswer(t *testing.T) {
	for _, marked := range []bool{true, false} {
		a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
			say(t, a, dm("2", "もう1つ"))
			if _, err := finishWith(l, "直しました。", true); err != nil {
				return "", err
			}
			if got := replied(a.chat.(*ChatMock)); !slices.Equal(got, []string{"1: 直しました。"}) {
				t.Errorf("before the next answer: %q", got)
			}
			l.OnTaken("2")
			if !marked {
				return finish(l, "済みました。")
			}
			l.OnText(`<reply dm="2">済みました。</reply>`)
			return finish(l, `<reply dm="2">済みました。</reply>`)
		})
		talk(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 済みました。"}) {
			t.Errorf("replied=%q", got)
		}
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("runs=%d", n)
		}
	}
}

func TestResultOfBackgroundWorkReplacesOnlyItsOwnAnswer(t *testing.T) {
	a, _, chat, _ := working(t, func(_ *Agent, l *claude.Live) (string, error) {
		if _, err := finish(l, "始めました。"); err != nil {
			return "", err
		}
		return finish(l, "終わりました。")
	}, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("3", "質問"))
		l.OnTaken("3")
		if _, err := finish(l, "答えです。"); err != nil {
			return "", err
		}
		return finish(l, "終わりました。")
	})
	talk(t, a, dm("1", "直して"))
	talk(t, a, dm("2", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 終わりました。", "3: 答えです。", "2: 終わりました。"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestDMNotHandedOverGoesToTheNextRunOnce(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "渡った"), dm("3", "渡らない1"), dm("4", "渡らない2"))
		l.OnTaken("2")
		return "", errors.New("crashed")
	}, answers("答え"))
	talk(t, a, dm("1", "直して"))
	runJobs(a)
	if got := replied(chat); len(got) != 2 || !strings.HasPrefix(got[0], "2: うまく動きませんでした") || got[1] != "4: 答え" {
		t.Errorf("replied=%q", got)
	}
	if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "(1) 渡らない1\n(2) 渡らない2") || strings.Contains(p[1], "渡った") {
		t.Errorf("prompts=%q", p)
	}
}

func TestDMAfterTheRunWaitsForTheNextOne(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		l.Close()
		say(t, a, dm("2", "次"))
		return finish(l, "直しました。")
	}, answers("次の答え"))
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え"}) {
		t.Errorf("replied=%q", got)
	}
	if p := prompts(llm); !slices.Equal(p, []string{"直して", "次"}) {
		t.Errorf("prompts=%q", p)
	}
}

func TestResetDuringWorkSeparatesLaterDMs(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, _ *claude.Live) (string, error) {
		say(t, a, dm("2", "渡らない"), dm("3", "!reset"), dm("4", "新しい話"))
		return "", errors.New("crashed")
	}, answers("前の続き"), answers("新しい答え"))
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); len(got) != 4 || !slices.Equal(got[1:], []string{"2: 前の続き", "3: 会話を新しく始めます。", "4: 新しい答え"}) {
		t.Errorf("replied=%q", got)
	}
	if got := reqs(llm); len(got) != 3 || got[1].Prompt != "渡らない" || got[2].Prompt != "新しい話" || got[2].Resume != "" {
		t.Errorf("reqs=%+v", got)
	}
}

func TestStopDuringWorkHandsOverNothingMore(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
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
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。"}) {
		t.Errorf("replied=%q", got)
	}
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("runs=%d", n)
	}
}

func pushedTo(l *claude.Live) string {
	l.Close()
	b, err := io.ReadAll(l)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func TestOnlyOwnerDMsJoinTheWork(t *testing.T) {
	var pushed string
	reply := event("9", "返信先の発言")
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, Msg{Dest: ChannelDest("c9"), ID: "2", Text: "チャンネルの依頼"},
			Msg{Dest: OwnerDM, ID: "3", Text: "DM の続き", Files: []string{"a.png"}, ReplyTo: &reply})
		if err := a.Enqueue(event("4", "ほかの人の発言")); err != nil {
			t.Error(err)
		}
		pushed = pushedTo(l)
		l.OnTaken("3")
		return finish(l, "直しました。")
	}, func(a *Agent, _ *claude.Live) (string, error) {
		say(t, a, dm("5", "チャンネルの作業中の DM"))
		return "チャンネルの答え", nil
	}, answers("DM の答え"))
	talk(t, a, dm("1", "直して"))
	for _, want := range []string{"DM の続き", "a.png", "返信先の発言", "external_event", `reply dm=\"3\"`} {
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
	if got := sentTo(chat); !slices.Equal(got, []string{"/3", "c9/2", "/5"}) {
		t.Errorf("sentTo=%q", got)
	}
}

func TestQuestionAnswersWaitForTheirTurn(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		pressFirst(t, a)
		if pushed := pushedTo(l); pushed != "" {
			t.Errorf("pushed=%s", pushed)
		}
		return finish(l, "直しました。")
	}, answers("進めました。"))
	askInDM(t, a)
	talk(t, a, dm("1", "直して"))
	if got := sent(chat); !slices.Equal(got, []string{"直しました。", "進めました。"}) {
		t.Errorf("sent=%q", got)
	}
	if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "どのバージョンにしますか") {
		t.Errorf("prompts=%q", p)
	}
}

func TestReplyWithAnUnknownIDGoesToTheNewestDM(t *testing.T) {
	const wrong = `<reply dm="99">15 時です。</reply>`
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		l.OnText(`例: <reply dm="98">引用</reply>`)
		say(t, a, dm("2", "A"), dm("3", "B"))
		l.OnTaken("2")
		l.OnTaken("3")
		l.OnText(wrong)
		l.OnText(`<reply dm="2">半分です。</reply>`)
		return finish(l, wrong+"直しました。")
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"3: 15 時です。", "2: 半分です。", "1: 直しました。"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestEmptyEndIsReportedAfterAReply(t *testing.T) {
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "進み具合は？"))
		l.OnTaken("2")
		l.OnText(`<reply dm="2">半分です。</reply>`)
		return finish(l, "")
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"2: 半分です。", "1: （返事が空でした）"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestDMAfterAWaitingResetStartsANewConversation(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, _ *claude.Live) (string, error) {
		say(t, a, dm("2", "A"), dm("3", "!reset"))
		return "チャンネルの答え", nil
	}, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("4", "B"))
		if pushed := pushedTo(l); pushed != "" {
			t.Errorf("joined the conversation to be reset: %s", pushed)
		}
		return finish(l, "A の答え")
	}, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("5", "C"))
		l.OnTaken("5")
		return finish(l, "B と C の答え")
	})
	talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "1", Text: "調べて"})
	if got := replied(chat); !slices.Equal(got, []string{"1: チャンネルの答え", "2: A の答え", "3: 会話を新しく始めます。", "5: B と C の答え"}) {
		t.Errorf("replied=%q", got)
	}
	if got := reqs(llm); len(got) != 3 || got[2].Prompt != "B" || got[2].Resume != "" {
		t.Errorf("reqs=%+v", got)
	}
}

func TestDMDoesNotOvertakeAWaitingAnswer(t *testing.T) {
	a, _, _, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		pressFirst(t, a)
		say(t, a, dm("2", "やっぱりいいえで"))
		return finish(l, "直しました。")
	}, answers("やめました。"))
	askInDM(t, a)
	talk(t, a, dm("1", "直して"))
	if p := prompts(llm); len(p) != 2 || !strings.Contains(p[1], "どのバージョンにしますか") || !strings.Contains(p[1], "(2) やっぱりいいえで") {
		t.Errorf("prompts=%q", p)
	}
}

func TestDMAfterASwitchWaitsForTheNextRun(t *testing.T) {
	a, _, _, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		if err := a.saveSetting(settingMode, "default"); err != nil {
			t.Error(err)
		}
		say(t, a, dm("2", "次"))
		if pushed := pushedTo(l); pushed != "" {
			t.Errorf("joined the work of the old setting: %s", pushed)
		}
		return finish(l, "直しました。")
	}, answers("次の答え"))
	talk(t, a, dm("1", "直して"))
	if got := reqs(llm); len(got) != 2 || got[1].Prompt != "次" || got[1].PermissionMode != "default" {
		t.Errorf("reqs=%+v", got)
	}
}

func TestWorkCutAfterItsAnswerIsReported(t *testing.T) {
	a, st, chat, _ := working(t, func(_ *Agent, l *claude.Live) (string, error) {
		if _, err := finish(l, "始めました。"); err != nil {
			return "", err
		}
		return "", errors.New("killed")
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); len(got) != 2 || got[0] != "1: 始めました。" || !strings.HasPrefix(got[1], "1: うまく動きませんでした") {
		t.Errorf("replied=%q", got)
	}
	if id, _ := session(st, ""); id != "s" {
		t.Errorf("session=%q", id)
	}
}

func TestAnswerIsNotRepeatedWhenTheNextRunNeverStarts(t *testing.T) {
	for _, crash := range []error{nil, errors.New("crashed")} {
		a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
			say(t, a, dm("2", "間際"))
			text, _ := finishWith(l, "直しました。", true)
			return text, crash
		}, answers("次の答え"))
		talk(t, a, dm("1", "直して"))
		if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: 次の答え"}) {
			t.Errorf("replied=%q", got)
		}
	}
}

func pressFirst(t *testing.T, a *Agent) {
	t.Helper()
	q := questions(a.st)[0]
	if err := a.Answer(t.Context(), "owner", q.ID, q.MessageID, 0); err != nil {
		t.Error(err)
	}
}

func TestQuotedMarkStaysInTheAnswer(t *testing.T) {
	const quoted = `<reply dm="98">引用</reply> と書きます。`
	a, _, chat, _ := working(t, func(_ *Agent, l *claude.Live) (string, error) {
		return finish(l, quoted)
	})
	talk(t, a, dm("1", "書き方は？"))
	if got := replied(chat); !slices.Equal(got, []string{"1: " + quoted}) {
		t.Errorf("replied=%q", got)
	}
}

func TestRestOfTheNextAnswerGoesToItsOwnDM(t *testing.T) {
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "もう1つ"))
		if _, err := finishWith(l, "直しました。", true); err != nil {
			return "", err
		}
		l.OnTaken("2")
		l.OnText(`<reply dm="2">はい。</reply>`)
		return finish(l, `<reply dm="2">はい。</reply>済みました。`)
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !slices.Equal(got, []string{"1: 直しました。", "2: はい。", "2: 済みました。"}) {
		t.Errorf("replied=%q", got)
	}
}

func TestChannelResetLetsDMsJoin(t *testing.T) {
	a, _, _, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, Msg{Dest: ChannelDest("c9"), ID: "2", Text: "!reset"}, dm("3", "質問"))
		if pushed := pushedTo(l); !strings.Contains(pushed, "質問") {
			t.Errorf("pushed=%q", pushed)
		}
		l.OnTaken("3")
		return finish(l, "直しました。")
	})
	talk(t, a, dm("1", "直して"))
}

func TestE2EDMDuringWorkIsAnswered(t *testing.T) {
	if os.Getenv("ASSIE_E2E") == "" {
		t.Skip("ASSIE_E2E=1 で動く")
	}
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\nexec claude \"$@\" --setting-sources '' --strict-mcp-config --tools Bash\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a, _, chat := newAgent(t, claude.CLI{Bin: bin})
	a.self, a.cfg.Claude.AgentModel, a.cfg.Claude.AllowedTools = "", "haiku", []string{"Bash(sleep *)"}
	a.permissions.allowed = a.cfg.Claude.AllowedTools
	say(t, a, dm("101", "sleep 6 を実行し、終わったら別の呼び出しで sleep 3 を実行して、最後に「作業完了」とだけ返事して。どちらも前景で。"))
	time.AfterFunc(5*time.Second, func() { say(t, a, dm("102", "日本の首都はどこ？")) })
	runJobs(a)
	got := replied(chat)
	if len(got) != 2 || !strings.HasPrefix(got[0], "102: ") || !strings.Contains(got[0], "東京") || !strings.HasPrefix(got[1], "101: ") || !strings.Contains(got[1], "作業完了") {
		t.Errorf("replied=%q", got)
	}
}
