package assistant

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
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

func shown(t *testing.T, a *Assistant, chat *ChatMock, command string) setting.Picker {
	t.Helper()
	converse(t, a, dm("m", command))
	synctest.Wait()
	calls := chat.PostPickerCalls()
	if len(calls) == 0 {
		t.Fatalf("%s: no picker", command)
	}
	return calls[len(calls)-1].P
}

func choose(t *testing.T, a *Assistant, p setting.Picker, label string) {
	t.Helper()
	n := slices.IndexFunc(p.Choices, func(c setting.Choice) bool { return c.Label == label })
	if err := a.Pick(t.Context(), "card", p.Key, n); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	synctest.Wait()
}

func switchMode(t *testing.T, a *Assistant, mode string) {
	t.Helper()
	update(t, a.st, func(s *store.State) { s.PermissionMode = mode })
	a.settings.OnSwitch()
}

func lastRun(t *testing.T, a *Assistant, llm *RunnerMock) claude.Request {
	t.Helper()
	runTurn(t, a, "x", "")
	return lastReq(llm)
}

func TestAssistant_Pick(t *testing.T) {
	t.Parallel()
	t.Run("owner switches model until reset", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			choose(t, a, shown(t, a, chat, "!model"), "Haiku 1")
			if got := lastRun(t, a, llm); got.Model != "haiku" {
				t.Errorf("model=%q", got.Model)
			}
			if a.digest.Config.ReaderModel != "haiku" || a.digest.Config.ReflectorModel != "sonnet" {
				t.Error("the reader and the reflector must not change")
			}
			choose(t, a, shown(t, a, chat, "!model"), "設定ファイルの値に戻す")
			if got := lastRun(t, a, llm); got.Model != "opus" {
				t.Errorf("model=%q", got.Model)
			}
		})
	})

	t.Run("owner switches mode across restart", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := withModels()
			a, _, chat := newAgent(t, llm)
			a.settings.Config.PermissionMode = "bypassPermissions"
			if got := lastRun(t, a, llm); got.PermissionMode != "bypassPermissions" {
				t.Errorf("the config file is trusted: %q", got.PermissionMode)
			}
			p := shown(t, a, chat, "!mode")
			choose(t, a, p, "acceptEdits")
			again, _ := restart(t, a, chat)
			if got := lastRun(t, again, llm); got.PermissionMode != "acceptEdits" {
				t.Errorf("mode=%q", got.PermissionMode)
			}
			if err := again.Pick(t.Context(), "card", p.Key, 0); !errors.Is(err, setting.ErrPickerClosed) {
				t.Errorf("a picker from before the restart: %v", err)
			}
		})
	})

	t.Run("leaves only after the choice is applied", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, withModels())
			p, end := shown(t, a, chat, "!mode"), make(chan struct{})
			chat.UpdatePickerFunc = func(context.Context, string, setting.Picker) error { <-end; return nil }
			if err := a.Pick(t.Context(), "card", p.Key, 0); err != nil {
				t.Fatal(err)
			}
			left := false
			a.LeaveWhenIdle(func() { left = true })
			synctest.Wait()
			if left {
				t.Error("left while the choice was being applied")
			}
			close(end)
			synctest.Wait()
			if !left {
				t.Error("did not leave")
			}
		})
	})
}
