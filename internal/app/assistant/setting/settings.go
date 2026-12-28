package setting

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Kind string

const (
	Model Kind = "agent_model"
	Mode  Kind = "permission_mode"
)

func (k Kind) in(s *store.State) *string {
	if k == Model {
		return &s.AgentModel
	}
	return &s.PermissionMode
}

type Chat interface {
	PostPicker(ctx context.Context, p Picker) error
	UpdatePicker(ctx context.Context, messageID string, p Picker) error
	Send(ctx context.Context, to talk.Place, replyTo, text string) error
}

type Settings struct {
	Config   config.Settings
	Store    *store.Store
	LLM      claude.Runner
	Chat     Chat
	Log      *slog.Logger
	Start    func(fn func())
	OnSwitch func()

	reloading sync.Mutex
	pickers   pickers
}

type Values struct {
	AllowedTools  []string
	Model         string
	ModelSwitched bool
	Mode          string
	ModeSwitched  bool
}

func (s *Settings) Reload() Values {
	if s.Config.Path == "" {
		return s.Last()
	}
	c, err := config.Load(s.Config.Path)
	if err != nil {
		s.Log.Warn("reload config", "err", err)
		return s.Last()
	}
	s.keep(c.Claude.AllowedTools, c.Claude.PermissionMode)
	return s.Last()
}

func (s *Settings) keep(allowed []string, mode string) {
	s.reloading.Lock()
	defer s.reloading.Unlock()
	s.Config.AllowedTools, s.Config.PermissionMode = allowed, mode
}

func (s *Settings) Last() Values {
	s.reloading.Lock()
	use, mode := Values{AllowedTools: s.Config.AllowedTools}, s.Config.PermissionMode
	s.reloading.Unlock()
	use.Model, use.ModelSwitched = s.effective(Model, s.Config.AgentModel)
	use.Mode, use.ModeSwitched = s.effective(Mode, mode)
	return use
}

func (s *Settings) effective(k Kind, configured string) (value string, switched bool) {
	v := s.switched(k)
	return cmp.Or(v, configured), v != ""
}

func (s *Settings) switched(k Kind) string {
	var v string
	s.Store.View(func(state store.State) { v = *k.in(&state) })
	if k == Mode && !slices.ContainsFunc(modes, func(c Choice) bool { return c.value == v }) {
		return ""
	}
	return v
}

func (s *Settings) save(k Kind, value string) error {
	var old string
	set := func(v string) error {
		return s.Store.Update(func(state *store.State) bool {
			p := k.in(state)
			old, *p = *p, v
			return old != v
		})
	}
	if err := set(value); err != nil {
		_ = set(old)
		return fmt.Errorf("保存できませんでした: %w", err)
	}
	s.OnSwitch()
	return nil
}
