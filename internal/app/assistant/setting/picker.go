package setting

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

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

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

	kind Kind
	used bool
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

type pickers struct {
	offering sync.Mutex

	mu     sync.Mutex
	latest map[Kind]Picker
}

func (p *pickers) open(n Picker) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest == nil {
		p.latest = map[Kind]Picker{}
	}
	p.latest[n.kind] = n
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
	if p.latest[c.kind].Key != c.Key {
		return errors.New("新しい選択肢を出したので、前の選択は使いません")
	}
	return fn()
}

func (s *Settings) Offer(untilStop, ctx context.Context, k Kind) error {
	s.pickers.offering.Lock()
	defer s.pickers.offering.Unlock()
	p := s.newPicker(untilStop, k)
	s.pickers.open(p)
	return s.Chat.PostPicker(ctx, p)
}

func (s *Settings) newPicker(untilStop context.Context, k Kind) Picker {
	p := Picker{Key: rand.Text(), Title: "本体の権限モード", kind: k}
	reset := Choice{Label: "設定ファイルの値に戻す", Description: "config.yaml の claude.permission_mode を使う"}
	var current string
	var switched bool
	var listErr error
	if k == Model {
		p.Title = "本体のモデル"
		reset.Description = "起動時に config.yaml から読んだ " + s.Config.AgentModel + " を使う"
		p.Choices, listErr = s.modelChoices(untilStop)
		use := s.Last()
		current, switched = use.Model, use.ModelSwitched
	} else {
		use := s.Reload()
		current, switched = use.Mode, use.ModeSwitched
		p.Choices = slices.Clone(modes)
	}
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

func (s *Settings) modelChoices(untilStop context.Context) ([]Choice, error) {
	untilStop, cancel := context.WithTimeout(untilStop, listTimeout)
	defer cancel()
	models, err := s.LLM.Models(untilStop, s.Config.StateDir)
	if err != nil {
		s.Log.Error("list models", "err", err)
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

func (s *Settings) Pick(untilStop context.Context, messageID, key string, n int) error {
	p, ok := s.pickers.take(key, n)
	if !ok {
		return ErrPickerClosed
	}
	s.Start(func() { s.applyChoice(untilStop, messageID, p, p.Choices[n]) })
	return nil
}

func (s *Settings) applyChoice(untilStop context.Context, messageID string, p Picker, c Choice) {
	ctx := context.WithoutCancel(untilStop)
	if p.kind == Model && c.value != "" {
		p.Result = c.Label + " を動かせるか確かめています。終わるまで元の値のままです。"
		if err := s.Chat.UpdatePicker(ctx, messageID, p); err != nil {
			s.Log.Error("update picker", "err", err)
		}
	}
	p.Result = s.pick(untilStop, p, c)
	err := s.Chat.UpdatePicker(ctx, messageID, p)
	if err == nil {
		return
	}
	s.Log.Error("update picker", "err", err)
	if err := s.Chat.Send(ctx, talk.OwnerDM, "", p.Result); err != nil {
		s.Log.Error("send", "err", err)
	}
}

func (s *Settings) pick(untilStop context.Context, p Picker, c Choice) string {
	err := s.tryModel(untilStop, p.kind, c)
	if err == nil {
		err = s.pickers.runIfLatest(p, func() error { return s.save(p.kind, c.value) })
	}
	if err != nil {
		s.Log.Warn("switch", "setting", p.kind, "value", c.value, "err", err)
		return "切り替えませんでした。元の値のままです。\n" + err.Error()
	}
	s.Log.Info("switch", "setting", p.kind, "value", c.value)
	if c.value == "" {
		return "設定ファイルの値に戻しました。次の作業から効きます。"
	}
	return c.Label + " に切り替えました。次の作業から効きます。"
}

func (s *Settings) tryModel(untilStop context.Context, k Kind, c Choice) error {
	if k != Model || c.value == "" {
		return nil
	}
	untilStop, cancel := context.WithTimeout(untilStop, tryTimeout)
	defer cancel()
	res, err := s.LLM.Run(untilStop, claude.Request{Model: c.value, System: "短く答える。", Prompt: "OK とだけ返す。", NoTools: true, Dir: s.Config.StateDir})
	if err != nil {
		return fmt.Errorf("%s を動かせませんでした: %w", c.Label, err)
	}
	if c.runs != "" && !slices.Contains(res.Models, c.runs) {
		return fmt.Errorf("%s を頼むと、別のモデルが動きました: %s", c.Label, strings.Join(res.Models, "、"))
	}
	return nil
}
