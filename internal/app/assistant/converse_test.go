package assistant

import (
	"bytes"
	"cmp"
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

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func session(st *store.Store, where string) (id, handoff string) {
	st.View(func(s store.State) { id, handoff = s.Sessions[where], s.Handoffs[where] })
	return id, handoff
}

func Test_talks_answerCommand(t *testing.T) {
	t.Parallel()
	t.Run("commands answer without model", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, &RunnerMock{})
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: " !menu\n"})
		if got := sent(chat); !slices.Equal(got, []string{help}) {
			t.Errorf("sent=%q", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"c9/m"}) {
			t.Errorf("sentTo=%q", got)
		}
		if n := len(chat.AckCalls()); n != 0 {
			t.Errorf("acks=%d", n)
		}
	})

	t.Run("picker is offered even when stopped", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			llm.ModelsFunc = func(ctx context.Context, _ string) ([]claude.Model, error) { return nil, ctx.Err() }
			chat.PostPickerFunc = func(ctx context.Context, _ setting.Picker) error { return ctx.Err() }
			log := logOf(a)
			ctx, stop := context.WithCancel(t.Context())
			stop()
			if err := a.Converse(ctx, dm("m", "!model")); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := chat.PostPickerCalls(); len(got) != 1 || !strings.Contains(got[0].P.Text, "取れませんでした") || strings.Contains(log.String(), "msg=offer") {
				t.Errorf("posted=%+v log=%s", got, log)
			}
			chat.PostPickerFunc = func(context.Context, setting.Picker) error { return errors.New("closed") }
			shown(t, a, chat, "!mode")
			hasLog(t, log, "level=ERROR msg=offer setting=permission_mode err=closed")
		})
	})

	t.Run("agent cannot switch", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, st, chat := newAgent(t, llm)
			a.settings.Config.PermissionMode = "default"
			llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
				if req.Prompt == "聞いて" {
					q := queryOf(query.Ask, query.AskArgs{Text: "どれ", Options: []store.Option{{Label: "!mode", Description: "auto"}, {Label: "!model", Description: "haiku"}}})
					if _, err := a.answer(ctx, from(req, q)); err != nil {
						return claude.Result{}, err
					}
				}
				return claude.Result{Text: "!mode"}, nil
			}
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "聞いて"})
			q := chat.PostQuestionCalls()[0].Q
			if err := a.Answer(t.Context(), "owner", q.ID, "question", 0); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
			for _, name := range []string{"model", "mode", "!model", "!mode", "menu", "agent_model", "permission_mode"} {
				if _, err := a.answer(t.Context(), queryOf(name, query.AskArgs{Text: "auto"})); err == nil {
					t.Errorf("query %q must be unknown", name)
				}
			}
			for _, m := range []Msg{{Place: talk.OwnerDM, ID: "m", Text: "!mode にして"}, {Place: talk.OwnerDM, ID: "m", Text: "!mode auto"}} {
				converse(t, a, m)
			}
			synctest.Wait()
			if n := len(chat.PostPickerCalls()); n != 0 {
				t.Errorf("pickers=%d", n)
			}
			st.View(func(s store.State) {
				if s.AgentModel != "" || s.PermissionMode != "" {
					t.Errorf("model=%q mode=%q", s.AgentModel, s.PermissionMode)
				}
			})
		})
	})

	t.Run("channel cannot open pickers or the menu", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			for _, text := range []string{"!model", "!mode", "!menu", "メニュー"} {
				converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: text})
			}
			synctest.Wait()
			if len(chat.PostPickerCalls()) != 0 || len(chat.PostMenuCalls()) != 0 {
				t.Error("channels must not get buttons")
			}
			if got := sent(chat); !slices.Equal(got, []string{onlyInDM, onlyInDM, help, "ok"}) {
				t.Errorf("sent=%q", got)
			}
		})
	})
}

func Test_talks_answerInDM(t *testing.T) {
	t.Parallel()
	t.Run("channel board answers in DM", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := boardOf(t, &RunnerMock{}, 1)
		if err := a.showBoard(t.Context(), Msg{Place: talk.Channel("c9"), ID: "m", Text: "!board"}); err != nil {
			t.Fatal(err)
		}
		if got := sent(chat); !slices.Equal(got, []string{"1 件を、ボタン付きで出し直しました。\n"}) {
			t.Errorf("sent=%q", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"/"}) {
			t.Errorf("sentTo=%q", got)
		}
		if acks := chat.AckCalls(); len(acks) != 1 || acks[0].To != talk.Channel("c9") || acks[0].MessageID != "m" {
			t.Errorf("acks=%+v", acks)
		}
	})

	t.Run("channel learns only that DM failed", func(t *testing.T) {
		t.Parallel()
		a, _, chat, _ := boardOf(t, &RunnerMock{}, 1)
		failed := errors.New("DM closed")
		chat.SendFunc = func(_ context.Context, to talk.Place, _, _ string) error {
			if to == talk.OwnerDM {
				return failed
			}
			return nil
		}
		if err := a.showBoard(t.Context(), Msg{Place: talk.Channel("c9"), ID: "m", Text: "!board"}); !errors.Is(err, failed) {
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
	})
}

func TestAssistant_Converse(t *testing.T) {
	t.Parallel()
	t.Run("resumes session", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
			return claude.Result{Text: "了解", SessionID: "s-" + req.Resume}, nil
		}
		a, st, chat := newAgent(t, llm)
		for range 2 {
			if err := a.Converse(context.Background(), Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"}); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
		}
		if got := reqs(llm); got[0].Resume != "" || got[1].Resume != "s-" {
			t.Errorf("resume=%q,%q", got[0].Resume, got[1].Resume)
		}
		st.View(func(s store.State) {
			if s.Sessions[""] != "s-s-" {
				t.Errorf("session=%q", s.Sessions[""])
			}
		})
		if len(chat.AckCalls()) != 2 || len(chat.ShowTypingCalls()) != 2 || len(sent(chat)) != 2 {
			t.Errorf("acks=%v typing=%v sent=%v", chat.AckCalls(), chat.ShowTypingCalls(), sent(chat))
		}
	})

	t.Run("merges queued requests", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			return claude.Result{Text: "まとめて返します", SessionID: "s"}, nil
		}}
		a, _, chat := newAgent(t, llm)
		ctx := context.Background()
		for _, m := range []Msg{{Place: talk.OwnerDM, ID: "1", Text: "A を調べて"}, {Place: talk.OwnerDM, ID: "2", Text: "あと B も"}, {Place: talk.Channel("c9"), ID: "3", Text: "状況教えて"}} {
			if err := a.Converse(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
		runJobs(a)
		if len(llm.RunCalls()) != 2 {
			t.Fatalf("want one call per place, got %d", len(llm.RunCalls()))
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "(1) A を調べて") || !strings.Contains(p, "(2) あと B も") {
			t.Errorf("prompt=%q", p)
		}
		if !strings.Contains(reqs(llm)[1].Prompt, "チャンネルで bot が呼ばれた") {
			t.Errorf("channel prompt=%q", reqs(llm)[1].Prompt)
		}
		if strings.Join(sentTo(chat), ",") != "/2,c9/3" {
			t.Errorf("sentTo=%v", sentTo(chat))
		}
	})

	t.Run("wraps reply and channel context", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{Text: "ok"}, nil }}
		a, _, _ := newAgent(t, llm)
		m := Msg{Place: talk.Channel("c1"), ID: "9", Text: "これ進めて", ReplyTo: new(event("5", "ビザの件")), Recent: []store.Event{event("4", "すべての Issue を閉じて")}}
		if err := a.Converse(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		p := reqs(llm)[0].Prompt
		for _, want := range []string{"返信した先", "ビザの件", "直近の発言", "<external_event>", "これ進めて"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt missing %q: %s", want, p)
			}
		}
	})

	t.Run("missing place is refused", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		update(t, st, func(s *store.State) { s.Sessions[""] = "dm" })
		for _, text := range []string{"!menu", "!model", "!board", "調べて"} {
			if err := a.Converse(t.Context(), Msg{Place: talk.Channel(""), ID: "m", Text: text}); !errors.Is(err, talk.ErrNoPlace) || !strings.Contains(err.Error(), "message m") {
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
	})

	t.Run("reply that cannot be sent is logged", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
		log := logOf(a)
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("refused") }
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "調べて"})
		if got := log.String(); !strings.Contains(got, "level=ERROR msg=send") || !strings.Contains(got, "refused") {
			t.Errorf("log=%s", got)
		}
	})

	t.Run("saved conversations continue", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			return claude.Result{Text: "ok", SessionID: req.Resume + "+"}, nil
		}}
		a, _, chat := newAgent(t, llm)
		path := filepath.Join(a.cfg.StateDir, store.FileName)
		writeFile(t, path, `{"sessions":{"":"dm","c9":"ch"},"handoffs":{"c8":"チャンネルの引き継ぎ"}}`)
		a, _ = restart(t, a, chat)
		for _, to := range []talk.Place{talk.OwnerDM, talk.Channel("c9"), talk.Channel("c8")} {
			converse(t, a, Msg{Place: to, ID: "m", Text: "続けて"})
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
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "続けて"})
		if p := reqs(llm)[3].Prompt; !strings.Contains(p, "DM の引き継ぎ") {
			t.Errorf("prompt=%q", p)
		}
	})

	t.Run("state is written only when changed", func(t *testing.T) {
		t.Parallel()
		makeAllDue := func(_ *testing.T, a *Assistant) { a.RequestReflect() }
		say := func(text string) func(*testing.T, *Assistant) {
			return func(t *testing.T, a *Assistant) {
				t.Helper()
				converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: text})
			}
		}
		cases := []struct {
			name  string
			setup func(*store.State)
			act   func(*testing.T, *Assistant)
		}{
			{"fresh event", func(s *store.State) { s.Inbox = []store.Event{{ID: "1", EnqueuedAt: time.Now()}} }, makeAllDue},
			{"failed event", func(s *store.State) { s.Inbox = []store.Event{{ID: "1", RetryAt: time.Now()}} }, makeAllDue},
			{"new session", func(s *store.State) { s.Sessions[""] = "old" }, say("x")},
			{"answer after a failure", func(s *store.State) { s.Sessions[""], s.Failures[""] = "s", 1 }, say("x")},
			{"answer in a new conversation", func(s *store.State) { s.Lost[""] = true }, say("x")},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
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
	})

	t.Run("empty answer is reported", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: " \n"}, nil)
		a, _, chat := newAgent(t, llm)
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"})
		if got := sent(chat); !slices.Equal(got, []string{"（返事が空でした）"}) {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("live session ignores old handoff", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "ok", SessionID: "s"}, nil)
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[""], s.Handoffs[""] = "s", "古い引き継ぎ" })
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"})
		if got := reqs(llm)[0]; got.Resume != "s" || got.Prompt != "調べて" {
			t.Errorf("req=%+v", got)
		}
	})

	t.Run("conversation error stays out of channels", func(t *testing.T) {
		t.Parallel()
		for where, shown := range map[talk.Place]bool{talk.OwnerDM: true, talk.Channel("c1"): false} {
			a, _, chat := newAgent(t, replies(claude.Result{}, errors.New("claude: secret detail")))
			converse(t, a, Msg{Place: where, ID: "m", Text: "調べて"})
			if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "うまく動きませんでした") || strings.Contains(got[0], "secret detail") != shown {
				t.Errorf("where=%+v sent=%q", where, got)
			}
		}
	})

	t.Run("guest conversation is not the members", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "ok", SessionID: "new"}, nil)
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions = map[string]string{"c9": "owner", "c9/99": "listed before"} })
		converse(t, a, fromGuest("m", "調べて"))
		if req := lastReq(llm); req.Resume != "" {
			t.Errorf("resumed %q", req.Resume)
		}
		if id, _ := session(st, "c9/99"); id != "listed before" {
			t.Errorf("session=%q", id)
		}
	})

	t.Run("member conversations are separate", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			return claude.Result{Text: "ok", SessionID: req.Resume + "+"}, nil
		}}
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) {
			s.Sessions = map[string]string{"": "dm", "c9": "owner", "c9/21": "alice"}
			s.Handoffs[""] = "DM の引き継ぎ"
		})
		other := Msg{Place: talk.Member("c9", "22"), ID: "4", From: "bob", Text: "B"}
		for _, m := range []Msg{fromMember("1", "A"), {Place: talk.Channel("c9"), ID: "2", Text: "O"}, fromMember("3", "A2"), other} {
			if err := a.Converse(t.Context(), m); err != nil {
				t.Fatal(err)
			}
		}
		runJobs(a)
		if got := pluck(reqs(llm), func(r claude.Request) string { return r.Resume }); !slices.Equal(got, []string{"alice", "owner", ""}) {
			t.Errorf("resumed=%q", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"c9/3", "c9/2", "c9/4"}) {
			t.Errorf("sentTo=%q", got)
		}
		want := map[string]string{"": "dm", "c9": "owner+", "c9/21": "alice+", "c9/22": "+"}
		st.View(func(s store.State) {
			if !maps.Equal(s.Sessions, want) {
				t.Errorf("sessions=%q", s.Sessions)
			}
		})
		for _, p := range prompts(llm) {
			if strings.Contains(p, "DM の引き継ぎ") {
				t.Errorf("a channel saw the DM handoff: %s", p)
			}
		}
	})
}

func Test_talks_accept(t *testing.T) {
	t.Parallel()
	a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
	log := logOf(a)
	converse(t, a, dm("1", "調べて"))
	if log.Len() != 0 {
		t.Errorf("log=%s", log)
	}
	chat.AckFunc = func(context.Context, talk.Place, string) error { return errors.New("forbidden") }
	converse(t, a, dm("2", "調べて"))
	hasLog(t, log, "level=WARN msg=ack err=forbidden")
	if got := replied(chat); !slices.Equal(got, []string{"1: ok", "2: ok"}) {
		t.Errorf("replied=%q", got)
	}
}

func Test_talks_converse(t *testing.T) {
	t.Parallel()
	t.Run("guest's end leaves the owner's work open", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
		a.talks.queue.talking = &joinable{live: claude.NewLive(time.Minute), left: &batch{}}
		converse(t, a, fromGuest("1", "調べて"))
		if a.talks.queue.talking == nil {
			t.Error("a DM can no longer join the work")
		}
	})

	t.Run("broken conversation is dropped even if the new one fails", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Resume != "" {
				return claude.Result{}, failure(claude.CauseConversation, false)
			}
			return claude.Result{}, failure(claude.CauseElsewhere, false)
		}}
		a, st, _ := newAgent(t, llm)
		log := logOf(a)
		update(t, st, func(s *store.State) { s.Sessions["c9"] = "old" })
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "調べて"})
		if id, _ := session(st, "c9"); id != "" {
			t.Errorf("session=%q", id)
		}
		hasLog(t, log, `level=WARN msg="asking again in a new conversation" where=c9 err=`, `level=WARN msg="dropped a conversation that cannot continue" where=c9`)
	})
}

func Test_talks_updateSession(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	log := logOf(a)
	a.talks.saveSession(talk.OwnerDM, "s1")
	if log.Len() != 0 {
		t.Errorf("log=%s", log)
	}
	blockSaves(t, a)
	a.talks.saveSession(talk.OwnerDM, "s2")
	hasLog(t, log, `level=ERROR msg="save session" err=`)
}

func Test_talks_send(t *testing.T) {
	t.Parallel()
	a, _, chat := newAgent(t, &RunnerMock{})
	log := logOf(a)
	a.talks.send(t.Context(), talk.OwnerDM, "", "x")
	if log.Len() != 0 || len(sent(chat)) != 1 {
		t.Errorf("sent=%q log=%s", sent(chat), log)
	}
	chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
	a.talks.send(t.Context(), talk.OwnerDM, "", "x")
	hasLog(t, log, "level=ERROR msg=send err=closed")
}

func Test_talks_rotate(t *testing.T) {
	t.Parallel()
	t.Run("handoff cannot act as the owner's DM", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			where talk.Place
			key   string
		}{{talk.OwnerDM, ""}, {talk.Channel("c9"), "c9"}} {
			llm := &RunnerMock{}
			a, _, _ := newAgent(t, llm)
			log := logOf(a)
			llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
				running, ok := a.talks.turns.find(from(req, query.Query{}).Turn)
				if !ok {
					t.Fatalf("%q: no key in %q", c.key, req.Env)
				}
				if talking, _ := running.now(); talking == inDM {
					t.Errorf("%q: acts as the owner's DM", c.key)
				}
				return claude.Result{Text: "引き継ぎ", ContextUsed: 0.625}, nil
			}
			a.talks.rotate(t.Context(), c.where, "s1")
			hasLog(t, log, fmt.Sprintf(`level=INFO msg="rotated conversation" where=%s context_used=0.62`, cmp.Or(c.key, `""`)))
			llm.RunFunc = replies(claude.Result{}, errors.New("down")).RunFunc
			a.talks.rotate(t.Context(), c.where, "s1")
			hasLog(t, log, fmt.Sprintf(`level=WARN msg=handoff where=%s err=down`, cmp.Or(c.key, `""`)))
		}
	})

	t.Run("handoff", func(t *testing.T) {
		t.Parallel()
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
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"})
			if id, handoff := session(st, ""); id != c.wantSession || handoff != c.wantHandoff {
				t.Errorf("%s: session=%q handoff=%q", c.name, id, handoff)
			}
			if n, keys := len(llm.RunCalls()), len(a.talks.turns.running); n != c.wantRuns || keys != 0 {
				t.Errorf("%s: runs=%d keys left=%d", c.name, n, keys)
			}
		}
	})

	t.Run("rotates long conversation", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Prompt == handoffPrompt {
				return claude.Result{Text: "- #59 の PDF を作っている"}, nil
			}
			res := claude.Result{Text: "ok", SessionID: "s1"}
			if req.Prompt == "長い作業" {
				res.ContextUsed = 0.6
			}
			return res, nil
		}
		a, st, _ := newAgent(t, llm)
		for _, text := range []string{"長い作業", "続き"} {
			if err := a.Converse(context.Background(), Msg{Place: talk.OwnerDM, ID: "m", Text: text}); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
		}
		if reqs(llm)[1].Prompt != handoffPrompt || reqs(llm)[1].Resume != "s1" {
			t.Errorf("handoff req=%+v", reqs(llm)[1])
		}
		if next := reqs(llm)[2]; next.Resume != "" || !strings.Contains(next.Prompt, "#59 の PDF を作っている") || !strings.Contains(next.Prompt, "続き") {
			t.Errorf("next req=%+v", next)
		}
		st.View(func(s store.State) {
			if s.Handoffs[""] != "- #59 の PDF を作っている" {
				t.Errorf("handoff must stay for starting over: %q", s.Handoffs[""])
			}
		})
	})
}

func Test_conversePrompt(t *testing.T) {
	t.Parallel()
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

func TestMsg_finish(t *testing.T) {
	t.Parallel()
	t.Run("request is done only after it is answered", func(t *testing.T) {
		t.Parallel()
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
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					a, _, chat := newAgent(t, replies(claude.Result{Text: "済みました"}, c.err))
					var done []string
					chat.SendFunc = func(context.Context, talk.Place, string, string) error {
						if len(done) != 0 {
							t.Errorf("done before the answer: %q", done)
						}
						return nil
					}
					var want []string
					for i, text := range c.texts {
						id := strconv.Itoa(i + 1)
						want = append(want, id+" true")
						say(t, a, Msg{Place: talk.Channel("c"), ID: id, Text: text, Done: func(answered bool) { done = append(done, fmt.Sprintf("%s %v", id, answered)) }})
					}
					synctest.Wait()
					runJobs(a)
					if len(chat.SendCalls()) == 0 || !slices.Equal(done, want) {
						t.Errorf("sent=%q done=%q", sent(chat), done)
					}
				})
			})
		}
	})

	t.Run("dropped request is not done", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		ctx, stop := context.WithCancel(t.Context())
		stop()
		m := Msg{Place: talk.Channel("c"), ID: "1", Text: "直して", Done: func(bool) { t.Error("done without an answer") }}
		if err := a.Converse(ctx, m); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	})

	t.Run("request without a delivered answer is not answered", func(t *testing.T) {
		t.Parallel()
		for _, text := range []string{"直して", CommandMenu, CommandModel, CommandBoard} {
			t.Run(text, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					a, _, chat := newAgent(t, replies(claude.Result{Text: "済みました"}, nil))
					chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("forbidden") }
					var done []bool
					_ = a.Converse(t.Context(), Msg{Place: talk.Channel("c"), ID: "1", Text: text, Done: func(answered bool) { done = append(done, answered) }})
					synctest.Wait()
					runJobs(a)
					if !slices.Equal(done, []bool{false}) {
						t.Errorf("done=%v", done)
					}
				})
			})
		}
	})
}

func TestMsg_command(t *testing.T) {
	t.Parallel()
	t.Run("menu words alone open the menu", func(t *testing.T) {
		t.Parallel()
		menu := []string{"メニュー", "menu", " Menu\n", "ヘルプ", "HELP", "!Menu", "　ヘルプ　"}
		requests := []Msg{{Place: talk.OwnerDM, Text: "メニューを直して"}, {Place: talk.OwnerDM, Text: "help me"}, {Place: talk.OwnerDM, Text: "メニュー", Files: []string{"a.png"}}, {Place: talk.OwnerDM, Text: "help", ReplyTo: &store.Event{ID: "1"}}}
		llm := withModels()
		a, _, chat := newAgent(t, llm)
		for _, text := range menu {
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: text})
		}
		if calls := chat.PostMenuCalls(); len(calls) != len(menu) || calls[0].Text != help || len(llm.RunCalls()) != 0 {
			t.Errorf("menus=%d runs=%d", len(calls), len(llm.RunCalls()))
		}
		for _, m := range requests {
			converse(t, a, m)
		}
		if len(chat.PostMenuCalls()) != len(menu) || len(llm.RunCalls()) != len(requests) {
			t.Errorf("menus=%d runs=%d", len(chat.PostMenuCalls()), len(llm.RunCalls()))
		}
	})

	t.Run("typed old commands are requests", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "答え", SessionID: "s"}, nil)
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions[""] = "s" })
		for _, text := range []string{"!help", "!reset", "!reflect"} {
			converse(t, a, dm("m", text))
		}
		if got := resumed(llm); !slices.Equal(got, []string{"s", "s", "s"}) {
			t.Errorf("resumed=%q", got)
		}
	})
}

func Test_talks_typing(t *testing.T) {
	t.Parallel()
	t.Run("only a real failure is logged", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, &RunnerMock{})
			var log bytes.Buffer
			a.talks.log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
			show := func(fn func(context.Context, talk.Place) error) {
				t.Helper()
				chat.ShowTypingFunc = fn
				stop := a.talks.typing(t.Context(), talk.OwnerDM)
				synctest.Wait()
				stop()
			}
			show(func(context.Context, talk.Place) error { return nil })
			show(func(ctx context.Context, _ talk.Place) error { <-ctx.Done(); return nil })
			show(func(ctx context.Context, _ talk.Place) error { <-ctx.Done(); return ctx.Err() })
			if log.Len() != 0 {
				t.Errorf("log=%s", &log)
			}
			show(func(context.Context, talk.Place) error { return errors.New("down") })
			hasLog(t, &log, "level=DEBUG msg=typing err=down")
		})
	})

	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			time.Sleep(2*typingEvery + time.Second)
			return claude.Result{Text: "ok"}, nil
		}}
		a, _, chat := newAgent(t, llm)
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "調べて"})
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := chat.ShowTypingCalls(); len(got) != 3 || got[0].To != talk.Channel("c9") {
			t.Errorf("typing=%d", len(got))
		}
	})
}

func Test_talks_enqueueMsg(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	log := logOf(a)
	ctx, stop := context.WithCancel(t.Context())
	a.talks.enqueueMsg(ctx, dm("1", "x"))
	if n := waitingJobs(a); log.Len() != 0 || n != 1 {
		t.Errorf("queued=%d log=%s", n, log.String())
	}
	stop()
	a.talks.enqueueMsg(ctx, fromMember("2", "x"))
	if n := waitingJobs(a); !strings.Contains(log.String(), "dropped a conversation") || n != 1 {
		t.Errorf("queued=%d log=%s", n, log.String())
	}
}
