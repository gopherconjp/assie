package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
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

func shown(t *testing.T, a *Assistant, chat *ChatMock, command string) Picker {
	t.Helper()
	converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: command})
	synctest.Wait()
	calls := chat.PostPickerCalls()
	if len(calls) == 0 {
		t.Fatalf("%s: no picker", command)
	}
	return calls[len(calls)-1].P
}

func choose(t *testing.T, a *Assistant, chat *ChatMock, p Picker, value string) string {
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

func current(p Picker) []string {
	var out []string
	for _, c := range p.Choices {
		if c.Current {
			out = append(out, c.value)
		}
	}
	return out
}

func lastRun(t *testing.T, a *Assistant, llm *RunnerMock) claude.Request {
	t.Helper()
	if _, err := a.runAgent(t.Context(), "x", ""); err != nil {
		t.Fatal(err)
	}
	return lastReq(llm)
}

func TestAssistant_Pick(t *testing.T) {
	t.Parallel()
	t.Run("owner switches model until reset", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			p := shown(t, a, chat, "!model")
			values := pluck(p.Choices, func(c Choice) string { return c.value })
			if !slices.Equal(values, []string{"opus", "haiku", ""}) || !slices.Equal(current(p), []string{"opus"}) || !strings.Contains(p.Text, "opus（設定ファイルの値）") {
				t.Errorf("picker=%+v", p)
			}
			if got := p.Choices[2].Description; !strings.Contains(got, "起動時に config.yaml から読んだ opus") {
				t.Errorf("reset=%q", got)
			}
			if p.Choices[1].Label != "Haiku 1" || p.Choices[1].Description != "haiku ・ quick" {
				t.Errorf("choice=%+v", p.Choices[1])
			}
			if got := choose(t, a, chat, p, "haiku"); !strings.Contains(got, "Haiku 1 に切り替えました") {
				t.Errorf("result=%q", got)
			}
			if probe := reqs(llm)[0]; probe.Model != "haiku" || !probe.NoTools || probe.Persist {
				t.Errorf("probe=%+v", probe)
			}
			if got := lastRun(t, a, llm); got.Model != "haiku" {
				t.Errorf("model=%q", got.Model)
			}
			if a.cfg.Claude.ReaderModel != "haiku" || a.cfg.Claude.ReflectorModel != "sonnet" {
				t.Error("the reader and the reflector must not change")
			}
			p = shown(t, a, chat, "!model")
			if !slices.Equal(current(p), []string{"haiku"}) || !strings.Contains(p.Text, "haiku（DM で切り替えた値）") {
				t.Errorf("picker=%+v", p)
			}
			if got := choose(t, a, chat, p, ""); !strings.Contains(got, "設定ファイルの値に戻しました") {
				t.Errorf("result=%q", got)
			}
			if got := lastRun(t, a, llm); got.Model != "opus" {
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
			{"refused", claude.Result{}, errors.New("no access"), "no access"},
			{"replaced", claude.Result{Models: []string{"o1"}}, nil, "別のモデルが動きました: o1"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					llm := withModels()
					a, st, chat := newAgent(t, llm)
					update(t, st, func(s *store.State) { s.AgentModel = "opus" })
					llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) { return c.res, c.err }
					got := choose(t, a, chat, shown(t, a, chat, "!model"), "haiku")
					if !strings.Contains(got, "切り替えませんでした") || !strings.Contains(got, c.want) || a.settings.switched(settingModel) != "opus" {
						t.Errorf("result=%q model=%q", got, a.settings.switched(settingModel))
					}
				})
			})
		}
	})

	t.Run("reset works without the model list", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, st, chat := newAgent(t, llm)
			update(t, st, func(s *store.State) { s.AgentModel = "gone" })
			llm.ModelsFunc = func(context.Context, string) ([]claude.Model, error) { return nil, errors.New("no list") }
			log := logOf(a)
			p := shown(t, a, chat, "!model")
			hasLog(t, log, `level=ERROR msg="list models" err="no list"`)
			if len(p.Choices) != 1 || p.Title != "本体のモデル" || current(p) != nil || !strings.Contains(p.Text, "no list") {
				t.Fatalf("picker=%+v", p)
			}
			choose(t, a, chat, p, "")
			if a.settings.switched(settingModel) != "" || len(llm.RunCalls()) != 0 {
				t.Errorf("model=%q", a.settings.switched(settingModel))
			}
		})
	})

	t.Run("owner switches mode across restart", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			a.settings.permissions.mode = "bypassPermissions"
			p := shown(t, a, chat, "!mode")
			values := pluck(p.Choices, func(c Choice) string { return c.value })
			if !slices.Equal(values, []string{"default", "acceptEdits", "auto", ""}) || !slices.Equal(current(p), []string{""}) || !strings.Contains(p.Text, "bypassPermissions（設定ファイルの値）") {
				t.Errorf("picker=%+v", p)
			}
			for _, c := range p.Choices {
				if c.Description == "" {
					t.Errorf("%s has no description", c.Label)
				}
			}
			choose(t, a, chat, p, "acceptEdits")
			if n := len(llm.RunCalls()); n != 0 {
				t.Errorf("a mode needs no trial run: %d", n)
			}
			reopened, err := store.Open(a.cfg.StateDir)
			if err != nil {
				t.Fatal(err)
			}
			again := New(a.cfg, reopened, llm, chat, "/bin/assie", a.log)
			if got := lastRun(t, again, llm); got.PermissionMode != "acceptEdits" {
				t.Errorf("mode=%q", got.PermissionMode)
			}
			if err := again.Pick(t.Context(), "card", p.Key, 0); !errors.Is(err, ErrPickerClosed) {
				t.Errorf("a picker from before the restart: %v", err)
			}
		})
	})

	t.Run("only the newest picker works once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, withModels())
			old, model := shown(t, a, chat, "!mode"), shown(t, a, chat, "!model")
			p := shown(t, a, chat, "!mode")
			for _, c := range []struct {
				key string
				n   int
			}{{old.Key, 1}, {"", 0}, {p.Key, -1}, {p.Key, len(p.Choices)}} {
				if err := a.Pick(t.Context(), "card", c.key, c.n); !errors.Is(err, ErrPickerClosed) {
					t.Errorf("%+v: %v", c, err)
				}
			}
			choose(t, a, chat, p, "acceptEdits")
			if err := a.Pick(t.Context(), "card", p.Key, 1); !errors.Is(err, ErrPickerClosed) {
				t.Errorf("second pick: %v", err)
			}
			synctest.Wait()
			if got := a.settings.switched(settingMode); got != "acceptEdits" {
				t.Errorf("mode=%q", got)
			}
			choose(t, a, chat, model, "haiku")
			if got := a.settings.switched(settingModel); got != "haiku" {
				t.Errorf("the other setting has its own picker: %q", got)
			}
		})
	})

	t.Run("slow trial does not override a newer picker", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			p := shown(t, a, chat, "!model")
			llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
				time.Sleep(10 * time.Second)
				return claude.Result{Models: []string{"h1"}}, nil
			}
			if err := a.Pick(t.Context(), "card", p.Key, 1); err != nil {
				t.Fatal(err)
			}
			shown(t, a, chat, "!model")
			time.Sleep(11 * time.Second)
			synctest.Wait()
			if calls := chat.UpdatePickerCalls(); len(calls) != 2 || !strings.Contains(calls[0].P.Result, "確かめています") || !strings.Contains(calls[1].P.Result, "新しい選択肢") || a.settings.switched(settingModel) != "" {
				t.Errorf("calls=%+v model=%q", calls, a.settings.switched(settingModel))
			}
		})
	})

	t.Run("failed save keeps the old value", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, chat := newAgent(t, withModels())
			update(t, st, func(s *store.State) { s.PermissionMode = "acceptEdits" })
			p := shown(t, a, chat, "!mode")
			if err := os.RemoveAll(a.cfg.StateDir); err != nil {
				t.Fatal(err)
			}
			chat.UpdatePickerFunc = func(context.Context, string, Picker) error { return errors.New("gone") }
			if got := choose(t, a, chat, p, "auto"); !strings.Contains(got, "保存できませんでした") || a.settings.switched(settingMode) != "acceptEdits" {
				t.Errorf("result=%q mode=%q", got, a.settings.switched(settingMode))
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
			a, _, chat := newAgent(t, llm)
			p := shown(t, a, chat, "!model")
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
			if err := a.Converse(ctx, dm("2", "!model")); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := chat.UpdatePickerCalls(); len(got) != 2 || !strings.Contains(got[1].P.Result, "切り替えませんでした") {
				t.Errorf("updated=%+v", got)
			}
			if got := chat.PostPickerCalls(); len(got) != 2 || !strings.Contains(got[1].P.Text, "取れませんでした") {
				t.Errorf("posted=%+v", got)
			}
			if got := a.settings.switched(settingModel); got != "" {
				t.Errorf("model=%q", got)
			}
			if got := sent(chat); len(got) != 0 {
				t.Errorf("sent=%q", got)
			}
		})
	})
}

func Test_settings_applyChoice(t *testing.T) {
	t.Parallel()
	mode, model := Picker{Key: "k", setting: settingMode}, Picker{Key: "k", setting: settingModel}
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
			a, _, chat := newAgent(t, withModels())
			log := logOf(a)
			a.settings.pickers.open(c.picker)
			a.settings.applyChoice(t.Context(), "card", c.picker, c.choice)
			if n := len(chat.UpdatePickerCalls()); n != c.shown || len(sent(chat)) != 0 || strings.Contains(log.String(), "level=ERROR") {
				t.Errorf("shown=%d sent=%q log=%s", n, sent(chat), log)
			}
		})
	}

	t.Run("result falls back to a new message", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, withModels())
		a.settings.pickers.open(mode)
		chat.UpdatePickerFunc = func(context.Context, string, Picker) error { return errors.New("gone") }
		log := logOf(a)
		a.settings.applyChoice(t.Context(), "card", mode, Choice{value: "auto"})
		if got := chat.SendCalls(); len(got) != 1 || got[0].To != talk.OwnerDM || got[0].ReplyTo != "" || strings.Contains(log.String(), "msg=send") {
			t.Errorf("sent=%+v log=%s", got, log)
		}
		hasLog(t, log, `level=ERROR msg="update picker" err=gone`)
		log = logOf(a)
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.settings.applyChoice(t.Context(), "card", model, haiku)
		hasLog(t, log, "level=ERROR msg=send err=closed")
		if n := strings.Count(log.String(), `level=ERROR msg="update picker" err=gone`); n != 2 {
			t.Errorf("the trial notice and the result both failed: %s", log)
		}
	})
}

func Test_settings_pick(t *testing.T) {
	t.Parallel()
	llm := withModels()
	a, _, _ := newAgent(t, llm)
	log := logOf(a)
	p := Picker{Key: "k", setting: settingModel}
	a.settings.pickers.open(p)
	a.settings.pick(t.Context(), p, Choice{Label: "Haiku", value: "haiku"})
	hasLog(t, log, "level=INFO msg=switch setting=agent_model value=haiku")
	if got := lastReq(llm); got.System != "短く答える。" || got.Prompt != "OK とだけ返す。" {
		t.Errorf("trial=%+v", got)
	}
	llm.RunFunc = replies(claude.Result{}, errors.New("down")).RunFunc
	a.settings.pick(t.Context(), p, Choice{Label: "Opus", value: "opus"})
	hasLog(t, log, "level=WARN msg=switch setting=agent_model value=opus err=")
}

func Test_settings_newPicker(t *testing.T) {
	t.Parallel()
	t.Run("picker fits in one select", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			llm.ModelsFunc = func(context.Context, string) ([]claude.Model, error) {
				return slices.Repeat([]claude.Model{{Value: "x"}}, 30), nil
			}
			p := shown(t, a, chat, "!model")
			if len(p.Choices) != maxChoices || p.Choices[maxChoices-1].value != "" || !p.Choices[maxChoices-1].Current || p.Choices[0].Label != "x" {
				t.Errorf("choices=%d %+v", len(p.Choices), p.Choices[maxChoices-1])
			}
		})
	})

	t.Run("picker shows the mode now in the config file", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, withModels())
			a.settings.permissions.path = filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, a.settings.permissions.path, "discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  permission_mode: auto\n")
			if p := shown(t, a, chat, "!mode"); !slices.Equal(current(p), []string{"auto"}) {
				t.Errorf("picker=%+v", p)
			}
			writeFile(t, a.settings.permissions.path, "discord: [broken")
			if p := shown(t, a, chat, "!mode"); !slices.Equal(current(p), []string{"auto"}) {
				t.Errorf("a broken file keeps the last value: %+v", p)
			}
		})
	})
}

func Test_settings_offer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, _, chat := newAgent(t, withModels())
		log := logOf(a)
		shown(t, a, chat, "!mode")
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		chat.PostPickerFunc = func(context.Context, Picker) error { return errors.New("closed") }
		shown(t, a, chat, "!mode")
		hasLog(t, log, "level=ERROR msg=offer setting=permission_mode err=closed")
	})
}

func Test_settings_effective(t *testing.T) {
	t.Parallel()
	t.Run("saved mode outside the choices is ignored", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"bypassPermissions", "dontAsk", "plan", "x"} {
			llm := withModels()
			a, st, _ := newAgent(t, llm)
			a.settings.permissions.mode = "plan"
			update(t, st, func(s *store.State) { s.PermissionMode = bad })
			if got := lastRun(t, a, llm); got.PermissionMode != "plan" {
				t.Errorf("%s: mode=%q", bad, got.PermissionMode)
			}
		}
		llm := withModels()
		a, _, _ := newAgent(t, llm)
		a.settings.permissions.mode = "bypassPermissions"
		if got := lastRun(t, a, llm); got.PermissionMode != "bypassPermissions" {
			t.Errorf("the config file is trusted as before: %q", got.PermissionMode)
		}
	})

	t.Run("status tells switched values", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		a.settings.permissions.mode = "default"
		status := func() string {
			var got map[string]any
			if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Status})), &got); err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal([]any{got["agent_model"], got["agent_model_switched"], got["permission_mode"], got["permission_mode_switched"]})
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		if got := status(); got != `["opus",false,"default",false]` {
			t.Errorf("status=%s", got)
		}
		update(t, st, func(s *store.State) { s.AgentModel, s.PermissionMode = "haiku", "auto" })
		if got := status(); got != `["haiku",true,"auto",true]` {
			t.Errorf("status=%s", got)
		}
	})
}
