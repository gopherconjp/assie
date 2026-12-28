package setting

//go:generate go tool mimic gen -o chat_mock_test.go -pkg setting -skip-ensure . Chat
//go:generate go tool mimic gen -o runner_mock_test.go -pkg setting github.com/gopherconjp/assie/internal/adapter/claude Runner

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func withModels() *RunnerMock {
	return &RunnerMock{
		ModelsFunc: func(context.Context, string) ([]claude.Model, error) {
			return []claude.Model{{Value: "default", Resolved: "o1", Name: "Default", Description: "d"}, {Value: "opus", Resolved: "o1", Name: "Opus 1", Description: "complex"}, {Value: "haiku", Resolved: "h1", Name: "Haiku 1", Description: "quick"}}, nil
		},
		RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			return claude.Result{Text: "ok", Models: []string{map[string]string{"opus": "o1", "haiku": "h1"}[req.Model]}}, nil
		},
	}
}

func newSettings(t *testing.T, llm claude.Runner) (*Settings, *store.Store, *ChatMock) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := &ChatMock{
		PostPickerFunc:   func(context.Context, Picker) error { return nil },
		UpdatePickerFunc: func(context.Context, string, Picker) error { return nil },
		SendFunc:         func(context.Context, talk.Place, string, string) error { return nil },
	}
	return &Settings{
		Config:   config.Settings{StateDir: dir, AgentModel: "opus", PermissionMode: "default"},
		Store:    st,
		LLM:      llm,
		Chat:     chat,
		Log:      slog.New(slog.DiscardHandler),
		Start:    func(fn func()) { go fn() },
		OnSwitch: func() {},
	}, st, chat
}

func logOf(a *Settings) *bytes.Buffer {
	var out bytes.Buffer
	a.Log = slog.New(slog.NewTextHandler(&out, nil))
	return &out
}

func pluck[C, T any](calls []C, f func(C) T) []T {
	out := make([]T, len(calls))
	for i, c := range calls {
		out[i] = f(c)
	}
	return out
}

func reqs(m *RunnerMock) []claude.Request {
	return pluck(m.RunCalls(), func(c RunnerMockRunCall) claude.Request { return c.Req })
}

func lastReq(m *RunnerMock) claude.Request {
	all := reqs(m)
	return all[len(all)-1]
}

func sent(c *ChatMock) []string {
	return pluck(c.SendCalls(), func(c ChatMockSendCall) string { return c.Text })
}

func replies(res claude.Result, err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return res, err }}
}

func update(t *testing.T, st *store.Store, fn func(*store.State)) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool { fn(s); return true }); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
}

func shown(t *testing.T, a *Settings, chat *ChatMock, k Kind) Picker {
	t.Helper()
	if err := a.Offer(t.Context(), t.Context(), k); err != nil {
		t.Fatal(err)
	}
	calls := chat.PostPickerCalls()
	return calls[len(calls)-1].P
}

func choose(t *testing.T, a *Settings, chat *ChatMock, p Picker, value string) string {
	t.Helper()
	n := slices.IndexFunc(p.Choices, func(c Choice) bool { return c.value == value })
	if err := a.Pick(t.Context(), "card", p.Key, n); err != nil {
		t.Fatalf("%s: %v", value, err)
	}
	synctest.Wait()
	calls := chat.UpdatePickerCalls()
	last := calls[len(calls)-1]
	if last.MessageID != "card" {
		t.Errorf("message=%q", last.MessageID)
	}
	return last.P.Result
}

func values(p Picker) []string {
	return pluck(p.Choices, func(c Choice) string { return c.value })
}

func current(p Picker) []string {
	var out []string
	for _, c := range p.Choices {
		if c.Current {
			out = append(out, c.value)
		}
	}
	return out
}

func TestSettings_Pick(t *testing.T) {
	t.Parallel()
	t.Run("owner switches model until reset", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newSettings(t, llm)
			p := shown(t, a, chat, Model)
			if !slices.Equal(values(p), []string{"opus", "haiku", ""}) || !slices.Equal(current(p), []string{"opus"}) || !strings.Contains(p.Text, "opus（設定ファイルの値）") {
				t.Errorf("picker=%+v", p)
			}
			if got := p.Choices[2].Description; got != "起動時に config.yaml から読んだ opus を使う" {
				t.Errorf("reset=%q", got)
			}
			if p.Choices[1].Label != "Haiku 1" || p.Choices[1].Description != "haiku ・ quick" {
				t.Errorf("choice=%+v", p.Choices[1])
			}
			if got := choose(t, a, chat, p, "haiku"); !strings.Contains(got, "Haiku 1 に切り替えました") {
				t.Errorf("result=%q", got)
			}
			if probe := reqs(llm)[0]; probe.Model != "haiku" || !probe.NoTools || probe.Persist || probe.Dir != a.Config.StateDir {
				t.Errorf("probe=%+v", probe)
			}
			if got := a.Last(); got.Model != "haiku" {
				t.Errorf("model=%q", got.Model)
			}
			p = shown(t, a, chat, Model)
			if !slices.Equal(current(p), []string{"haiku"}) || !strings.Contains(p.Text, "haiku（DM で切り替えた値）") {
				t.Errorf("picker=%+v", p)
			}
			if got := choose(t, a, chat, p, ""); !strings.Contains(got, "設定ファイルの値に戻しました") {
				t.Errorf("result=%q", got)
			}
			if got := a.Last(); got.Model != "opus" {
				t.Errorf("model=%q", got.Model)
			}
		})
	})

	t.Run("unusable model keeps the old one", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			res  claude.Result
			err  error
			want string
		}{
			{"refused", claude.Result{}, errors.New("no access"), "Haiku 1 を動かせませんでした: no access"},
			{"replaced", claude.Result{Models: []string{"o1", "s1"}}, nil, "別のモデルが動きました: o1、s1"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					llm := withModels()
					a, st, chat := newSettings(t, llm)
					update(t, st, func(s *store.State) { s.AgentModel = "opus" })
					llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) { return c.res, c.err }
					got := choose(t, a, chat, shown(t, a, chat, Model), "haiku")
					if !strings.Contains(got, "切り替えませんでした") || !strings.Contains(got, c.want) || a.switched(Model) != "opus" {
						t.Errorf("result=%q model=%q", got, a.switched(Model))
					}
				})
			})
		}
	})

	t.Run("reset works without the model list", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, st, chat := newSettings(t, llm)
			update(t, st, func(s *store.State) { s.AgentModel = "gone" })
			llm.ModelsFunc = func(context.Context, string) ([]claude.Model, error) { return nil, errors.New("no list") }
			log := logOf(a)
			p := shown(t, a, chat, Model)
			hasLog(t, log, `level=ERROR msg="list models" err="no list"`)
			if len(p.Choices) != 1 || p.Title != "本体のモデル" || current(p) != nil || !strings.Contains(p.Text, "今の値: gone（DM で切り替えた値）") || !strings.Contains(p.Text, "no list") {
				t.Fatalf("picker=%+v", p)
			}
			choose(t, a, chat, p, "")
			if a.switched(Model) != "" || len(llm.RunCalls()) != 0 {
				t.Errorf("model=%q", a.switched(Model))
			}
		})
	})

	t.Run("owner switches mode", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newSettings(t, llm)
			a.Config.PermissionMode = "bypassPermissions"
			switches := 0
			a.OnSwitch = func() { switches++ }
			p := shown(t, a, chat, Mode)
			if p.Title != "本体の権限モード" || !slices.Equal(values(p), []string{"default", "acceptEdits", "auto", ""}) || !slices.Equal(current(p), []string{""}) || !strings.Contains(p.Text, "bypassPermissions（設定ファイルの値）") {
				t.Errorf("picker=%+v", p)
			}
			for _, c := range p.Choices {
				if c.Label != cmp.Or(c.value, "設定ファイルの値に戻す") || c.Description == "" {
					t.Errorf("choice=%+v", c)
				}
			}
			choose(t, a, chat, p, "acceptEdits")
			if got := a.Last().Mode; got != "acceptEdits" || switches != 1 || len(llm.RunCalls()) != 0 {
				t.Errorf("mode=%q switches=%d trials=%d", got, switches, len(llm.RunCalls()))
			}
		})
	})

	t.Run("only the newest picker works once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newSettings(t, withModels())
			old, model := shown(t, a, chat, Mode), shown(t, a, chat, Model)
			p := shown(t, a, chat, Mode)
			for _, c := range []struct {
				key string
				n   int
			}{{old.Key, 1}, {"", 0}, {p.Key, -1}, {p.Key, len(p.Choices)}, {p.Key, len(p.Choices) + 1}} {
				if err := a.Pick(t.Context(), "card", c.key, c.n); !errors.Is(err, ErrPickerClosed) || !strings.Contains(err.Error(), "`!menu` から出し直してください") {
					t.Errorf("%+v: %v", c, err)
				}
			}
			choose(t, a, chat, p, "acceptEdits")
			if err := a.Pick(t.Context(), "card", p.Key, 1); !errors.Is(err, ErrPickerClosed) {
				t.Errorf("second pick: %v", err)
			}
			synctest.Wait()
			if got := a.switched(Mode); got != "acceptEdits" {
				t.Errorf("mode=%q", got)
			}
			choose(t, a, chat, model, "haiku")
			if got := a.switched(Model); got != "haiku" {
				t.Errorf("the other setting has its own picker: %q", got)
			}
		})
	})

	t.Run("slow trial does not override a newer picker", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newSettings(t, llm)
			p := shown(t, a, chat, Model)
			llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
				time.Sleep(10 * time.Second)
				return claude.Result{Models: []string{"h1"}}, nil
			}
			if err := a.Pick(t.Context(), "card", p.Key, 1); err != nil {
				t.Fatal(err)
			}
			shown(t, a, chat, Model)
			time.Sleep(11 * time.Second)
			synctest.Wait()
			if calls := chat.UpdatePickerCalls(); len(calls) != 2 || !strings.Contains(calls[0].P.Result, "確かめています") || !strings.Contains(calls[1].P.Result, "新しい選択肢") || a.switched(Model) != "" {
				t.Errorf("calls=%+v model=%q", calls, a.switched(Model))
			}
		})
	})

	t.Run("failed save keeps the old value", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, chat := newSettings(t, withModels())
			update(t, st, func(s *store.State) { s.PermissionMode = "acceptEdits" })
			p := shown(t, a, chat, Mode)
			if err := os.RemoveAll(a.Config.StateDir); err != nil {
				t.Fatal(err)
			}
			chat.UpdatePickerFunc = func(context.Context, string, Picker) error { return errors.New("gone") }
			if got := choose(t, a, chat, p, "auto"); !strings.Contains(got, "保存できませんでした") || a.switched(Mode) != "acceptEdits" {
				t.Errorf("result=%q mode=%q", got, a.switched(Mode))
			}
			if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "切り替えませんでした") {
				t.Errorf("the result must reach the owner: %q", got)
			}
		})
	})

	t.Run("stop cuts model checks but shows the result", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newSettings(t, llm)
			p := shown(t, a, chat, Model)
			llm.ModelsFunc = func(ctx context.Context, _ string) ([]claude.Model, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			llm.RunFunc = func(ctx context.Context, _ claude.Request) (claude.Result, error) {
				<-ctx.Done()
				return claude.Result{}, ctx.Err()
			}
			chat.PostPickerFunc = func(ctx context.Context, _ Picker) error { return ctx.Err() }
			chat.UpdatePickerFunc = func(ctx context.Context, _ string, _ Picker) error { return ctx.Err() }
			ctx, stop := context.WithCancel(t.Context())
			if err := a.Pick(ctx, "card", p.Key, 1); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			stop()
			synctest.Wait()
			if err := a.Offer(ctx, t.Context(), Model); err != nil {
				t.Error(err)
			}
			if got := chat.UpdatePickerCalls(); len(got) != 2 || !strings.Contains(got[1].P.Result, "切り替えませんでした") {
				t.Errorf("updated=%+v", got)
			}
			if got := chat.PostPickerCalls(); len(got) != 2 || !strings.Contains(got[1].P.Text, "取れませんでした") {
				t.Errorf("posted=%+v", got)
			}
			if got := a.switched(Model); got != "" {
				t.Errorf("model=%q", got)
			}
			if got := sent(chat); len(got) != 0 {
				t.Errorf("sent=%q", got)
			}
		})
	})
}

func TestSettings_applyChoice(t *testing.T) {
	t.Parallel()
	mode, model := Picker{Key: "k", kind: Mode}, Picker{Key: "k", kind: Model}
	haiku := Choice{Label: "Haiku", value: "haiku"}
	for _, c := range []struct {
		name   string
		picker Picker
		choice Choice
		shown  int
	}{
		{"model is tried first", model, haiku, 2},
		{"mode is not tried", mode, Choice{value: "auto"}, 1},
		{"reset model is not tried", model, Choice{}, 1},
		{"reset mode is not tried", mode, Choice{}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a, _, chat := newSettings(t, withModels())
			log := logOf(a)
			a.pickers.open(c.picker)
			a.applyChoice(t.Context(), "card", c.picker, c.choice)
			if n := len(chat.UpdatePickerCalls()); n != c.shown || len(sent(chat)) != 0 || strings.Contains(log.String(), "level=ERROR") {
				t.Errorf("shown=%d sent=%q log=%s", n, sent(chat), log)
			}
		})
	}

	t.Run("mode is saved without a trial", func(t *testing.T) {
		t.Parallel()
		llm := withModels()
		a, st, _ := newSettings(t, llm)
		update(t, st, func(s *store.State) { s.PermissionMode = "default" })
		log := logOf(a)
		a.pickers.open(mode)
		for _, want := range []string{"auto", "acceptEdits", ""} {
			a.applyChoice(t.Context(), "card", mode, Choice{value: want})
			reopened, err := store.Open(a.Config.StateDir)
			if err != nil {
				t.Fatal(err)
			}
			reopened.View(func(s store.State) {
				if s.PermissionMode != want || len(llm.RunCalls()) != 0 {
					t.Errorf("saved=%q want=%q trials=%d", s.PermissionMode, want, len(llm.RunCalls()))
				}
			})
		}
		hasLog(t, log, "msg=switch setting=permission_mode value=auto")
		path := filepath.Join(a.Config.StateDir, "state.json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		a.applyChoice(t.Context(), "card", mode, Choice{})
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the same value must not be written again: %v", err)
		}
	})

	t.Run("result falls back to a new message", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newSettings(t, withModels())
		a.pickers.open(mode)
		chat.UpdatePickerFunc = func(context.Context, string, Picker) error { return errors.New("gone") }
		log := logOf(a)
		a.applyChoice(t.Context(), "card", mode, Choice{value: "auto"})
		if got := chat.SendCalls(); len(got) != 1 || got[0].To != talk.OwnerDM || got[0].ReplyTo != "" || strings.Contains(log.String(), "msg=send") {
			t.Errorf("sent=%+v log=%s", got, log)
		}
		hasLog(t, log, `level=ERROR msg="update picker" err=gone`)
		log = logOf(a)
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.applyChoice(t.Context(), "card", model, haiku)
		hasLog(t, log, "level=ERROR msg=send err=closed")
		if n := strings.Count(log.String(), `level=ERROR msg="update picker" err=gone`); n != 2 {
			t.Errorf("the trial notice and the result both failed: %s", log)
		}
	})
}

func Test_pickers_take(t *testing.T) {
	t.Parallel()
	var p pickers
	p.open(Picker{Key: "b", kind: Mode, Choices: modes})
	for _, c := range []struct {
		key string
		ok  bool
	}{{"a", false}, {"c", false}, {"b", true}, {"b", false}, {"a", false}, {"c", false}} {
		if got, ok := p.take(c.key, 0); ok != c.ok || ok && got.Key != c.key {
			t.Errorf("%s: got=%+v ok=%v", c.key, got, ok)
		}
	}
}

func Test_pickers_runIfLatest(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"a", "c"} {
		var p pickers
		p.open(Picker{Key: "b", kind: Mode})
		if err := p.runIfLatest(Picker{Key: key, kind: Mode}, func() error { t.Errorf("%s: ran", key); return nil }); err == nil {
			t.Errorf("%s: want an error", key)
		}
	}
}

func TestSettings_modelChoices(t *testing.T) {
	t.Parallel()
	t.Run("leaves out only the default", func(t *testing.T) {
		t.Parallel()
		llm := withModels()
		a, _, _ := newSettings(t, llm)
		llm.ModelsFunc = func(context.Context, string) ([]claude.Model, error) {
			return []claude.Model{{Value: "a"}, {Value: "default"}, {Value: "z"}}, nil
		}
		got, err := a.modelChoices(t.Context())
		if err != nil || !slices.Equal(values(Picker{Choices: got}), []string{"a", "z"}) {
			t.Errorf("choices=%+v err=%v", got, err)
		}
	})

	t.Run("gives up on a stuck list", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, _ := newSettings(t, llm)
			llm.ModelsFunc = func(ctx context.Context, _ string) ([]claude.Model, error) { <-ctx.Done(); return nil, ctx.Err() }
			start := time.Now()
			if _, err := a.modelChoices(t.Context()); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 30*time.Second {
				t.Errorf("err=%v took=%s", err, time.Since(start))
			}
		})
	})
}

func TestSettings_pick(t *testing.T) {
	t.Parallel()
	llm := withModels()
	a, _, _ := newSettings(t, llm)
	log := logOf(a)
	p := Picker{Key: "k", kind: Model}
	a.pickers.open(p)
	a.pick(t.Context(), p, Choice{Label: "Haiku", value: "haiku"})
	hasLog(t, log, "level=INFO msg=switch setting=agent_model value=haiku")
	if got := lastReq(llm); got.System != "短く答える。" || got.Prompt != "OK とだけ返す。" {
		t.Errorf("trial=%+v", got)
	}
	llm.RunFunc = replies(claude.Result{}, errors.New("down")).RunFunc
	a.pick(t.Context(), p, Choice{Label: "Opus", value: "opus"})
	hasLog(t, log, "level=WARN msg=switch setting=agent_model value=opus err=")
}

func TestSettings_newPicker(t *testing.T) {
	t.Parallel()
	t.Run("picker fits in one select", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newSettings(t, llm)
			llm.ModelsFunc = func(context.Context, string) ([]claude.Model, error) {
				return slices.Repeat([]claude.Model{{Value: "x"}}, 30), nil
			}
			p := shown(t, a, chat, Model)
			if len(p.Choices) != 25 || p.Choices[24].value != "" || !p.Choices[24].Current || p.Choices[0].Label != "x" {
				t.Errorf("choices=%d %+v", len(p.Choices), p.Choices[24])
			}
		})
	})

	t.Run("shows the value at the time the list came", func(t *testing.T) {
		t.Parallel()
		llm := withModels()
		a, st, chat := newSettings(t, llm)
		update(t, st, func(s *store.State) { s.AgentModel = "haiku" })
		list := llm.ModelsFunc
		llm.ModelsFunc = func(ctx context.Context, dir string) ([]claude.Model, error) {
			update(t, st, func(s *store.State) { s.AgentModel = "" })
			return list(ctx, dir)
		}
		if p := shown(t, a, chat, Model); !slices.Equal(current(p), []string{"opus"}) || !strings.Contains(p.Text, "opus（設定ファイルの値）") {
			t.Errorf("picker=%+v", p)
		}
	})

	t.Run("picker shows the mode now in the config file", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newSettings(t, withModels())
			a.Config.Path = filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, a.Config.Path, "discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  permission_mode: auto\n")
			if p := shown(t, a, chat, Mode); !slices.Equal(current(p), []string{"auto"}) {
				t.Errorf("picker=%+v", p)
			}
			writeFile(t, a.Config.Path, "discord: [broken")
			if p := shown(t, a, chat, Mode); !slices.Equal(current(p), []string{"auto"}) {
				t.Errorf("a broken file keeps the last value: %+v", p)
			}
		})
	})
}

func TestSettings_Offer(t *testing.T) {
	t.Parallel()
	a, _, chat := newSettings(t, withModels())
	chat.PostPickerFunc = func(context.Context, Picker) error { return errors.New("closed") }
	if err := a.Offer(t.Context(), t.Context(), Mode); err == nil || err.Error() != "closed" {
		t.Errorf("err=%v", err)
	}
}
