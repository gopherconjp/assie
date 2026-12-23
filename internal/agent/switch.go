package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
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

var ErrPickerClosed = errors.New("この選択肢はもう使えません。変えるなら、`!menu` から出し直してください。")

type pickers struct {
	offering sync.Mutex

	mu     sync.Mutex
	latest map[setting]Picker
	used   map[string]bool
}

func (p *pickers) open(n Picker) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest == nil {
		p.latest, p.used = map[setting]Picker{}, map[string]bool{}
	}
	delete(p.used, p.latest[n.setting].Key)
	p.latest[n.setting] = n
}

func (p *pickers) take(key string, n int) (Picker, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.latest {
		if c.Key == key && !p.used[key] && n >= 0 && n < len(c.Choices) {
			p.used[key] = true
			return c, true
		}
	}
	return Picker{}, false
}

func (p *pickers) ifLatest(c Picker, fn func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest[c.setting].Key != c.Key {
		return errors.New("新しい選択肢を出したので、前の選択は使いません")
	}
	return fn()
}

func (a *Agent) switched(k setting) string {
	var v string
	a.st.View(func(s store.State) { v = *k.in(&s) })
	if k == settingMode && !slices.ContainsFunc(modes, func(c Choice) bool { return c.value == v }) {
		return ""
	}
	return v
}

func (a *Agent) offer(ctx context.Context, k setting) error {
	a.pickers.offering.Lock()
	defer a.pickers.offering.Unlock()
	p := a.newPicker(ctx, k)
	a.pickers.open(p)
	return a.chat.PostPicker(ctx, p)
}

func (a *Agent) newPicker(ctx context.Context, k setting) Picker {
	p := Picker{Key: rand.Text(), Title: "本体の権限モード", setting: k}
	var configured string
	var listErr error
	if k == settingModel {
		p.Title, configured = "本体のモデル", a.cfg.Claude.AgentModel
		p.Choices, listErr = a.modelChoices(ctx)
	} else {
		configured = a.configuredMode()
		p.Choices = slices.Clone(modes)
	}
	saved := a.switched(k)
	current, source := cmp.Or(saved, configured), "設定ファイルの値"
	if saved != "" {
		source = "DM で切り替えた値"
	}
	p.Choices = append(p.Choices[:min(len(p.Choices), maxChoices-1)], Choice{Label: "設定ファイルの値に戻す", Description: "config.yaml の claude." + string(k) + " を使う"})
	i := slices.IndexFunc(p.Choices, func(c Choice) bool { return c.value == current })
	if i < 0 && saved == "" {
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

func (a *Agent) configuredMode() string {
	if a.cfg.Path != "" {
		if c, err := config.Load(a.cfg.Path); err == nil {
			return c.Claude.PermissionMode
		}
	}
	a.permMu.Lock()
	defer a.permMu.Unlock()
	return a.permMode
}

func (a *Agent) modelChoices(ctx context.Context) ([]Choice, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	models, err := a.llm.Models(ctx, a.cfg.StateDir)
	if err != nil {
		a.log.Error("list models", "err", err)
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

func (a *Agent) Pick(ctx context.Context, messageID, key string, n int) error {
	p, ok := a.pickers.take(key, n)
	if !ok {
		return ErrPickerClosed
	}
	go func() {
		p.Result = a.pick(ctx, p, p.Choices[n])
		if err := a.chat.UpdatePicker(ctx, messageID, p); err != nil {
			a.log.Error("update picker", "err", err)
			a.send(ctx, "", "", p.Result)
		}
	}()
	return nil
}

func (a *Agent) pick(ctx context.Context, p Picker, c Choice) string {
	err := a.tryModel(ctx, p.setting, c)
	if err == nil {
		err = a.pickers.ifLatest(p, func() error { return a.saveSetting(p.setting, c.value) })
	}
	if err != nil {
		a.log.Warn("switch", "setting", p.setting, "value", c.value, "err", err)
		return "切り替えませんでした。元の値のままです。\n" + err.Error()
	}
	a.log.Info("switch", "setting", p.setting, "value", c.value)
	if c.value == "" {
		return "設定ファイルの値に戻しました。次の作業から効きます。"
	}
	return c.Label + " に切り替えました。次の作業から効きます。"
}

func (a *Agent) tryModel(ctx context.Context, k setting, c Choice) error {
	if k != settingModel || c.value == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, tryTimeout)
	defer cancel()
	res, err := a.llm.Run(ctx, claude.Request{Model: c.value, System: "短く答える。", Prompt: "OK とだけ返す。", NoTools: true, Dir: a.cfg.StateDir})
	if err != nil {
		return fmt.Errorf("%s を動かせませんでした: %w", c.Label, err)
	}
	if c.runs != "" && !slices.Contains(res.Models, c.runs) {
		return fmt.Errorf("%s を頼むと、別のモデルが動きました: %s", c.Label, strings.Join(res.Models, "、"))
	}
	return nil
}

func (a *Agent) saveSetting(k setting, value string) error {
	var old string
	set := func(v string) error {
		return a.st.Update(func(s *store.State) bool {
			p := k.in(s)
			old, *p = *p, v
			return old != v
		})
	}
	if err := set(value); err != nil {
		_ = set(old)
		return fmt.Errorf("保存できませんでした: %w", err)
	}
	return nil
}
