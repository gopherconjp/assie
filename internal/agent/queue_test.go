package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gopherconjp/assie/internal/claude"
)

func TestDMLeftByTheWorkComesBeforeLaterOnes(t *testing.T) {
	a, _, chat, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, Msg{Dest: ChannelDest("c9"), ID: "2", Text: "チャンネルの依頼"}, dm("3", "渡った"))
		l.OnTaken("3")
		say(t, a, dm("4", "渡らない"))
		return "", errors.New("crashed")
	}, func(a *Agent, _ *claude.Live) (string, error) {
		say(t, a, dm("5", "終わったあと"))
		return "チャンネルの答え", nil
	}, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("6", "追い越さない"))
		if pushed := pushedTo(l); pushed != "" {
			t.Errorf("overtook a waiting DM: %s", pushed)
		}
		return finish(l, "残りの答え")
	}, answers("あとの答え"))
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); len(got) != 4 || !slices.Equal(got[1:], []string{"2: チャンネルの答え", "4: 残りの答え", "6: あとの答え"}) {
		t.Errorf("replied=%q", got)
	}
	if p := prompts(llm); len(p) != 4 || p[2] != "渡らない" || !strings.Contains(p[3], "(1) 終わったあと\n(2) 追い越さない") {
		t.Errorf("prompts=%q", p)
	}
}

func TestDMHandedOverBeforeASwitchIsNotRunAgain(t *testing.T) {
	a, _, _, llm := working(t, func(a *Agent, l *claude.Live) (string, error) {
		say(t, a, dm("2", "渡った"), dm("3", "渡らない"))
		if err := a.saveSetting(settingMode, "default"); err != nil {
			t.Error(err)
		}
		l.OnTaken("2")
		return finish(l, "直しました。")
	}, answers("残りの答え"))
	talk(t, a, dm("1", "直して"))
	if p := prompts(llm); !slices.Equal(p, []string{"直して", "渡らない"}) {
		t.Errorf("prompts=%q", p)
	}
}

func TestEveryDMSentAtOnceIsHandledOnce(t *testing.T) {
	const senders = 40
	llm := &RunnerMock{}
	a, _, _ := newAgent(t, llm)
	var sending sync.WaitGroup
	handled := map[string]int{}
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		if req.Prompt == "直して" {
			var half sync.WaitGroup
			for i := range senders {
				send := func() { say(t, a, dm(fmt.Sprint(100+i), fmt.Sprintf("依頼%d。", i))) }
				if i%2 == 0 {
					half.Go(send)
				} else {
					sending.Go(send)
				}
			}
			half.Wait()
			for i := range senders {
				if i%4 == 0 {
					req.Live.OnTaken(fmt.Sprint(100 + i))
				}
			}
			req.Live.Close()
			return claude.Result{}, errors.New("crashed")
		}
		for i := range senders {
			handled[fmt.Sprint(100+i)] += strings.Count(req.Prompt, fmt.Sprintf("依頼%d。", i))
		}
		return claude.Result{Text: "答え", SessionID: "s"}, nil
	}
	talk(t, a, dm("1", "直して"))
	sending.Wait()
	runJobs(a)
	for i := range senders {
		want := 1
		if i%4 == 0 {
			want = 0
		}
		if n := handled[fmt.Sprint(100+i)]; n != want {
			t.Errorf("DM %d ran %d more times, want %d", 100+i, n, want)
		}
	}
}
