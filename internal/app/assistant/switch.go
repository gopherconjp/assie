package assistant

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/member"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type setting string

const (
	settingModel setting = "agent_model"
	settingMode  setting = "permission_mode"
)

func (k setting) in(s *store.State) *string {
	if k == settingModel {
		return &s.AgentModel
	}
	return &s.PermissionMode
}

type Choice struct {
	Label       string
	Description string
	Current     bool

	value string
	runs  string
}

type Picker struct {
	Key     string
	Title   string
	Text    string
	Choices []Choice
	Result  string

	setting setting
	used    bool
}

const (
	maxChoices  = 25
	listTimeout = 30 * time.Second
	tryTimeout  = time.Minute
)

var modes = []Choice{
	{value: "default", Label: "default", Description: "allowed_tools にない編集・コマンドは、すべて使う前に尋ねる"},
	{value: "acceptEdits", Label: "acceptEdits", Description: "作業ディレクトリの中の編集と、mkdir・mv・cp などのファイル操作を尋ねない"},
	{value: "auto", Label: "auto", Description: "ほとんど尋ねない。代わりに分類器が確かめ、危ないとみなした操作を止める。対応しないモデルでは default で動く"},
}

var ErrPickerClosed = errors.New("この選択肢は、もう選んだか、古くなっています。結果が出たあとに変えるなら、`!menu` から出し直してください。")

type settings struct {
	cfg      config.Settings
	st       *store.Store
	llm      claude.Runner
	chat     Chat
	log      *slog.Logger
	onSwitch func()

	permissions permissionFile
	pickers     pickers
	roster      member.Roster
}

type pickers struct {
	offering sync.Mutex

	mu     sync.Mutex
	latest map[setting]Picker
}

func (p *pickers) open(n Picker) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest == nil {
		p.latest = map[setting]Picker{}
	}
	p.latest[n.setting] = n
}

func (p *pickers) take(key string, n int) (Picker, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, c := range p.latest {
		if c.Key == key && !c.used && n >= 0 && n < len(c.Choices) {
			c.used = true
			p.latest[k] = c
			return c, true
		}
	}
	return Picker{}, false
}

func (p *pickers) runIfLatest(c Picker, fn func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest[c.setting].Key != c.Key {
		return errors.New("新しい選択肢を出したので、前の選択は使いません")
	}
	return fn()
}

func (s *settings) switched(k setting) string {
	var v string
	s.st.View(func(state store.State) { v = *k.in(&state) })
	if k == settingMode && !slices.ContainsFunc(modes, func(c Choice) bool { return c.value == v }) {
		return ""
	}
	return v
}

func (s *settings) effective(k setting, configured string) (value string, switched bool) {
	v := s.switched(k)
	return cmp.Or(v, configured), v != ""
}

type agentSettings struct {
	allowed       []string
	model         string
	modelSwitched bool
	mode          string
	modeSwitched  bool
}

func (s *settings) reload() agentSettings { return s.resolve(s.permissions.reload()) }

func (s *settings) last() agentSettings { return s.resolve(s.permissions.last()) }

func (s *settings) resolve(allowed []string, mode string) agentSettings {
	use := agentSettings{allowed: allowed}
	use.model, use.modelSwitched = s.effective(settingModel, s.cfg.AgentModel)
	use.mode, use.modeSwitched = s.effective(settingMode, mode)
	return use
}

func (s *settings) offer(untilStop, ctx context.Context, k setting) error {
	s.pickers.offering.Lock()
	defer s.pickers.offering.Unlock()
	p := s.newPicker(untilStop, k)
	s.pickers.open(p)
	return s.chat.PostPicker(ctx, p)
}

func (s *settings) newPicker(untilStop context.Context, k setting) Picker {
	p := Picker{Key: rand.Text(), Title: "本体の権限モード", setting: k}
	reset := Choice{Label: "設定ファイルの値に戻す", Description: "config.yaml の claude.permission_mode を使う"}
	var configured string
	var listErr error
	if k == settingModel {
		p.Title, configured = "本体のモデル", s.cfg.AgentModel
		reset.Description = "起動時に config.yaml から読んだ " + configured + " を使う"
		p.Choices, listErr = s.modelChoices(untilStop)
	} else {
		_, configured = s.permissions.reload()
		p.Choices = slices.Clone(modes)
	}
	current, switched := s.effective(k, configured)
	source := "設定ファイルの値"
	if switched {
		source = "DM で切り替えた値"
	}
	p.Choices = append(p.Choices[:min(len(p.Choices), maxChoices-1)], reset)
	i := slices.IndexFunc(p.Choices, func(c Choice) bool { return c.value == current })
	if i < 0 && !switched {
		i = len(p.Choices) - 1
	}
	if i >= 0 {
		p.Choices[i].Current = true
	}
	p.Text = fmt.Sprintf("今の値: %s（%s）\n選んだものは次の作業から効きます。動いている作業は変わりません。", current, source)
	if listErr != nil {
		p.Text += "\nモデルの一覧を claude から取れませんでした: " + listErr.Error()
	}
	return p
}

func (s *settings) modelChoices(untilStop context.Context) ([]Choice, error) {
	untilStop, cancel := context.WithTimeout(untilStop, listTimeout)
	defer cancel()
	models, err := s.llm.Models(untilStop, s.cfg.StateDir)
	if err != nil {
		s.log.Error("list models", "err", err)
		return nil, err
	}
	var out []Choice
	for _, m := range models {
		if m.Value != "default" {
			out = append(out, Choice{value: m.Value, runs: m.Resolved, Label: cmp.Or(m.Name, m.Value), Description: m.Value + " ・ " + m.Description})
		}
	}
	return out, nil
}

func (a *Assistant) Pick(untilStop context.Context, messageID, key string, n int) error {
	p, ok := a.settings.pickers.take(key, n)
	if !ok {
		return ErrPickerClosed
	}
	a.Go(func() { a.settings.applyChoice(untilStop, messageID, p, p.Choices[n]) })
	return nil
}

func (s *settings) applyChoice(untilStop context.Context, messageID string, p Picker, c Choice) {
	ctx := context.WithoutCancel(untilStop)
	if p.setting == settingModel && c.value != "" {
		p.Result = c.Label + " を動かせるか確かめています。終わるまで元の値のままです。"
		if err := s.chat.UpdatePicker(ctx, messageID, p); err != nil {
			s.log.Error("update picker", "err", err)
		}
	}
	p.Result = s.pick(untilStop, p, c)
	err := s.chat.UpdatePicker(ctx, messageID, p)
	if err == nil {
		return
	}
	s.log.Error("update picker", "err", err)
	if err := s.chat.Send(ctx, talk.OwnerDM, "", p.Result); err != nil {
		s.log.Error("send", "err", err)
	}
}

func (s *settings) pick(untilStop context.Context, p Picker, c Choice) string {
	err := s.tryModel(untilStop, p.setting, c)
	if err == nil {
		err = s.pickers.runIfLatest(p, func() error { return s.saveSetting(p.setting, c.value) })
	}
	if err != nil {
		s.log.Warn("switch", "setting", p.setting, "value", c.value, "err", err)
		return "切り替えませんでした。元の値のままです。\n" + err.Error()
	}
	s.log.Info("switch", "setting", p.setting, "value", c.value)
	if c.value == "" {
		return "設定ファイルの値に戻しました。次の作業から効きます。"
	}
	return c.Label + " に切り替えました。次の作業から効きます。"
}

func (s *settings) tryModel(untilStop context.Context, k setting, c Choice) error {
	if k != settingModel || c.value == "" {
		return nil
	}
	untilStop, cancel := context.WithTimeout(untilStop, tryTimeout)
	defer cancel()
	res, err := s.llm.Run(untilStop, claude.Request{Model: c.value, System: "短く答える。", Prompt: "OK とだけ返す。", NoTools: true, Dir: s.cfg.StateDir})
	if err != nil {
		return fmt.Errorf("%s を動かせませんでした: %w", c.Label, err)
	}
	if c.runs != "" && !slices.Contains(res.Models, c.runs) {
		return fmt.Errorf("%s を頼むと、別のモデルが動きました: %s", c.Label, strings.Join(res.Models, "、"))
	}
	return nil
}

func (s *settings) saveSetting(k setting, value string) error {
	var old string
	set := func(v string) error {
		return s.st.Update(func(state *store.State) bool {
			p := k.in(state)
			old, *p = *p, v
			return old != v
		})
	}
	if err := set(value); err != nil {
		_ = set(old)
		return fmt.Errorf("保存できませんでした: %w", err)
	}
	s.onSwitch()
	return nil
}
