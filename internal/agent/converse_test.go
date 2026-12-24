package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

func session(st *store.Store, where string) (id, handoff string) {
	st.View(func(s store.State) { id, handoff = s.Sessions[where], s.Handoffs[where] })
	return id, handoff
}

func TestCommandsAnswerWithoutModel(t *testing.T) {
	a, _, chat := newAgent(t, &RunnerMock{})
	talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "m", Text: " !menu\n"})
	if got := sent(chat); !slices.Equal(got, []string{help}) {
		t.Errorf("sent=%q", got)
	}
	if got := sentTo(chat); !slices.Equal(got, []string{"c9/m"}) {
		t.Errorf("sentTo=%q", got)
	}
	if n := len(chat.AckCalls()); n != 0 {
		t.Errorf("acks=%d", n)
	}
}

func TestChannelBoardAnswersInDM(t *testing.T) {
	a, _, chat, _ := boardOf(t, &RunnerMock{}, 1)
	if err := a.showBoard(t.Context(), Msg{Dest: ChannelDest("c9"), ID: "m", Text: "!board"}); err != nil {
		t.Fatal(err)
	}
	if got := sent(chat); !slices.Equal(got, []string{"1 件を、ボタン付きで出し直しました。\n"}) {
		t.Errorf("sent=%q", got)
	}
	if got := sentTo(chat); !slices.Equal(got, []string{"/"}) {
		t.Errorf("sentTo=%q", got)
	}
	if acks := chat.AckCalls(); len(acks) != 1 || acks[0].To != ChannelDest("c9") || acks[0].MessageID != "m" {
		t.Errorf("acks=%+v", acks)
	}
}

func TestChannelLearnsOnlyThatDMFailed(t *testing.T) {
	a, _, chat, _ := boardOf(t, &RunnerMock{}, 1)
	failed := errors.New("DM closed")
	chat.SendFunc = func(_ context.Context, to Dest, _, _ string) error {
		if to == OwnerDM {
			return failed
		}
		return nil
	}
	if err := a.showBoard(t.Context(), Msg{Dest: ChannelDest("c9"), ID: "m", Text: "!board"}); !errors.Is(err, failed) {
		t.Errorf("err=%v", err)
	}
	if got := sentTo(chat); !slices.Equal(got, []string{"/", "c9/m"}) {
		t.Errorf("sentTo=%q", got)
	}
	if got := sent(chat); got[len(got)-1] != dmFailed {
		t.Errorf("sent=%q", got)
	}
	if n := len(chat.AckCalls()); n != 0 {
		t.Errorf("acks=%d", n)
	}
}

func TestMissingDestIsRefused(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	update(t, st, func(s *store.State) { s.Sessions[""] = "dm" })
	for _, text := range []string{"!menu", "!model", "!board", "調べて"} {
		if err := a.Converse(t.Context(), Msg{Dest: ChannelDest(""), ID: "m", Text: text}); !errors.Is(err, ErrNoDest) || !strings.Contains(err.Error(), "message m") {
			t.Errorf("%s: err=%v", text, err)
		}
	}
	runJobs(a)
	if id, _ := session(st, ""); id != "dm" {
		t.Errorf("dm session=%q", id)
	}
	if len(sent(chat)) != 0 || len(chat.PostMenuCalls()) != 0 || len(chat.AckCalls()) != 0 {
		t.Errorf("sentTo=%q menus=%d acks=%+v", sentTo(chat), len(chat.PostMenuCalls()), chat.AckCalls())
	}
}

func TestReplyThatCannotBeSentIsLogged(t *testing.T) {
	a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
	var log bytes.Buffer
	a.log = slog.New(slog.NewTextHandler(&log, nil))
	chat.SendFunc = func(context.Context, Dest, string, string) error { return errors.New("refused") }
	talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "m", Text: "調べて"})
	if got := log.String(); !strings.Contains(got, "level=ERROR msg=send") || !strings.Contains(got, "refused") {
		t.Errorf("log=%s", got)
	}
}

func TestSavedConversationsContinue(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		return claude.Result{Text: "ok", SessionID: req.Resume + "+"}, nil
	}}
	a, _, chat := newAgent(t, llm)
	path := filepath.Join(a.cfg.StateDir, store.FileName)
	writeFile(t, path, `{"sessions":{"":"dm","c9":"ch"},"handoffs":{"c8":"チャンネルの引き継ぎ"}}`)
	a, _ = restart(t, a, chat)
	for _, to := range []Dest{OwnerDM, ChannelDest("c9"), ChannelDest("c8")} {
		talk(t, a, Msg{Dest: to, ID: "m", Text: "続けて"})
	}
	if got := pluck(reqs(llm), func(r claude.Request) string { return r.Resume }); !slices.Equal(got, []string{"dm", "ch", ""}) {
		t.Errorf("resumed=%q", got)
	}
	if p := reqs(llm)[2].Prompt; !strings.Contains(p, "チャンネルの引き継ぎ") {
		t.Errorf("prompt=%q", p)
	}
	if s := savedState(t, a); !maps.Equal(s.Sessions, map[string]string{"": "dm+", "c9": "ch+", "c8": "+"}) || !maps.Equal(s.Handoffs, map[string]string{"c8": "チャンネルの引き継ぎ"}) {
		t.Errorf("sessions=%q handoffs=%q", s.Sessions, s.Handoffs)
	}
	writeFile(t, path, `{"sessions":{},"handoffs":{"":"DM の引き継ぎ"}}`)
	a, _ = restart(t, a, chat)
	talk(t, a, Msg{Dest: OwnerDM, ID: "m", Text: "続けて"})
	if p := reqs(llm)[3].Prompt; !strings.Contains(p, "DM の引き継ぎ") {
		t.Errorf("prompt=%q", p)
	}
}

func TestStateIsWrittenOnlyWhenChanged(t *testing.T) {
	makeAllDue := func(_ *testing.T, a *Agent) { a.makeAllDue() }
	say := func(text string) func(*testing.T, *Agent) {
		return func(t *testing.T, a *Agent) { talk(t, a, Msg{Dest: OwnerDM, ID: "m", Text: text}) }
	}
	cases := []struct {
		name  string
		setup func(*store.State)
		act   func(*testing.T, *Agent)
	}{
		{"fresh event", func(s *store.State) { s.Inbox = []store.Event{{ID: "1", EnqueuedAt: time.Now()}} }, makeAllDue},
		{"failed event", func(s *store.State) { s.Inbox = []store.Event{{ID: "1", RetryAt: time.Now()}} }, makeAllDue},
		{"new session", func(s *store.State) { s.Sessions[""] = "old" }, say("x")},
		{"answer after a failure", func(s *store.State) { s.Sessions[""], s.Failures[""] = "s", 1 }, say("x")},
		{"answer in a new conversation", func(s *store.State) { s.Lost[""] = true }, say("x")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, st, _ := newAgent(t, replies(claude.Result{Text: "ok", SessionID: "s"}, nil))
			update(t, st, c.setup)
			path := filepath.Join(a.cfg.StateDir, "state.json")
			for _, want := range []bool{true, false} {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				c.act(t, a)
				if _, err := os.Stat(path); (err == nil) != want {
					t.Errorf("written=%v, want %v", err == nil, want)
				}
			}
		})
	}
}

func TestEmptyAnswerIsReported(t *testing.T) {
	llm := replies(claude.Result{Text: " \n"}, nil)
	a, _, chat := newAgent(t, llm)
	talk(t, a, Msg{Dest: OwnerDM, ID: "m", Text: "調べて"})
	if got := sent(chat); !slices.Equal(got, []string{"（返事が空でした）"}) {
		t.Errorf("sent=%q", got)
	}
}

func TestRotation(t *testing.T) {
	cases := []struct {
		name        string
		used        float64
		handoff     string
		err         error
		wantSession string
		wantHandoff string
		wantRuns    int
	}{
		{"below the threshold", 0.49, "引き継ぎ", nil, "s1", "", 1},
		{"at the threshold", 0.5, " 引き継ぎ\n", nil, "", "引き継ぎ", 2},
		{"empty handoff keeps the session", 0.9, " ", nil, "s1", "", 2},
		{"failed handoff keeps the session", 0.9, "途中", errors.New("timeout"), "s1", "", 2},
	}
	for _, c := range cases {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Prompt == handoffPrompt {
				return claude.Result{Text: c.handoff}, c.err
			}
			return claude.Result{Text: "ok", SessionID: "s1", ContextUsed: c.used}, nil
		}}
		a, st, _ := newAgent(t, llm)
		talk(t, a, Msg{Dest: OwnerDM, ID: "m", Text: "調べて"})
		if id, handoff := session(st, ""); id != c.wantSession || handoff != c.wantHandoff {
			t.Errorf("%s: session=%q handoff=%q", c.name, id, handoff)
		}
		if n := len(llm.RunCalls()); n != c.wantRuns {
			t.Errorf("%s: runs=%d", c.name, n)
		}
	}
}

func TestLiveSessionIgnoresOldHandoff(t *testing.T) {
	llm := replies(claude.Result{Text: "ok", SessionID: "s"}, nil)
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) { s.Sessions[""], s.Handoffs[""] = "s", "古い引き継ぎ" })
	talk(t, a, Msg{Dest: OwnerDM, ID: "m", Text: "調べて"})
	if got := reqs(llm)[0]; got.Resume != "s" || got.Prompt != "調べて" {
		t.Errorf("req=%+v", got)
	}
}

func TestConversePromptSections(t *testing.T) {
	reply, recent := event("5", "返信先"), event("4", "直近")
	cases := []struct {
		name          string
		inChannel     bool
		handoff       string
		msgs          []Msg
		want, without []string
	}{
		{"channel without recent", true, "", []Msg{{Text: "A"}}, []string{"bot が呼ばれた", "オーナーからの依頼\n\nA"}, []string{"直近の発言", "返信した先"}},
		{"DM ignores recent", false, "引き継ぎ文", []Msg{{Text: "A", Recent: []store.Event{recent}}}, []string{"引き継ぎ文", "A"}, []string{"直近", "bot が呼ばれた"}},
		{"replies of every message", false, "", []Msg{{Text: "A", ReplyTo: &reply}, {Text: "B"}}, []string{"返信先", "(1) A\n(2) B", "まとめて1通で返す"}, []string{"引き継ぎ"}},
		{"only a file", false, "", []Msg{{Files: []string{"a.png"}}}, []string{"[添付: a.png]"}, []string{"依頼"}},
		{"only a file in a channel", true, "", []Msg{{Files: []string{"a.png"}}}, []string{"オーナーからの依頼\n\n[添付: a.png]"}, []string{"（なし）"}},
		{"files of every message", false, "", []Msg{{Text: "A", Files: []string{"a.png", "b.pdf"}}, {Text: "B"}}, []string{"(1) A\n[添付: a.png]\n[添付: b.pdf]\n(2) B"}, nil},
	}
	for _, c := range cases {
		got := conversePrompt(c.inChannel, c.handoff, c.msgs)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q in %s", c.name, w, got)
			}
		}
		for _, w := range c.without {
			if strings.Contains(got, w) {
				t.Errorf("%s: unwanted %q in %s", c.name, w, got)
			}
		}
	}
}

func TestRequestIsDoneOnlyAfterItIsAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		texts []string
		err   error
	}{
		"conversation": {texts: []string{"直して"}},
		"merged":       {texts: []string{"直して", "急ぎで"}},
		"failed":       {texts: []string{"直して"}, err: errors.New("crashed")},
		"menu":         {texts: []string{CommandMenu}},
		"board":        {texts: []string{CommandBoard}},
		"only in a DM": {texts: []string{CommandModel}},
		"mode":         {texts: []string{CommandMode}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, _, chat := newAgent(t, replies(claude.Result{Text: "済みました"}, c.err))
				var done []string
				chat.SendFunc = func(context.Context, Dest, string, string) error {
					if len(done) != 0 {
						t.Errorf("done before the answer: %q", done)
					}
					return nil
				}
				var want []string
				for i, text := range c.texts {
					id := strconv.Itoa(i + 1)
					want = append(want, id+" true")
					say(t, a, Msg{Dest: ChannelDest("c"), ID: id, Text: text, Done: func(answered bool) { done = append(done, fmt.Sprintf("%s %v", id, answered)) }})
				}
				synctest.Wait()
				runJobs(a)
				if len(chat.SendCalls()) == 0 || !slices.Equal(done, want) {
					t.Errorf("sent=%q done=%q", sent(chat), done)
				}
			})
		})
	}
}

func TestDroppedRequestIsNotDone(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	ctx, stop := context.WithCancel(t.Context())
	stop()
	m := Msg{Dest: ChannelDest("c"), ID: "1", Text: "直して", Done: func(bool) { t.Error("done without an answer") }}
	if err := a.Converse(ctx, m); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
}

func TestRequestWithoutADeliveredAnswerIsNotAnswered(t *testing.T) {
	for _, text := range []string{"直して", CommandMenu, CommandModel, CommandBoard} {
		t.Run(text, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, _, chat := newAgent(t, replies(claude.Result{Text: "済みました"}, nil))
				chat.SendFunc = func(context.Context, Dest, string, string) error { return errors.New("forbidden") }
				var done []bool
				_ = a.Converse(t.Context(), Msg{Dest: ChannelDest("c"), ID: "1", Text: text, Done: func(answered bool) { done = append(done, answered) }})
				synctest.Wait()
				runJobs(a)
				if !slices.Equal(done, []bool{false}) {
					t.Errorf("done=%v", done)
				}
			})
		})
	}
}
