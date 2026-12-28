package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/handover"
)

type process struct {
	log       *slog.Logger
	self      string
	copied    string
	link      *handover.Link
	startedAt time.Time
	troubles  troubles

	channelName   func(channelID string) string
	accountEmail  func() (string, error)
	keepCheckouts func(ctx context.Context, dir string) ([]string, error)
}

func (p *process) binary() string { return cmp.Or(p.copied, p.self) }

const deployAccepted = "入れ替えを受け付けました。新しい版の準備ができて、動いている作業と待っている依頼がなくなったら切り替わります。待たずに続けてかまいません。進み具合と失敗の理由は assie status の deploy に出ます。"

func (p *process) deployFor(t *turn) (string, error) {
	if t.member() != "" {
		return "", errors.New("オーナーではない人の依頼からは、常駐プロセスを入れ替えられません")
	}
	return p.requestDeploy()
}

func (p *process) requestDeploy() (string, error) {
	if p.link == nil {
		return "", errors.New("入れ替えを受け付けられません。launchd から再起動してください")
	}
	if err := p.link.RequestDeploy(); err != nil {
		return "", fmt.Errorf("入れ替えを受け付けられません: %w", err)
	}
	return deployAccepted, nil
}

func (p *process) deploy() *handover.Status {
	if p.link == nil {
		return nil
	}
	d := p.link.Deploy()
	if d == nil {
		return nil
	}
	shown := *d
	shown.At = localSecond(d.At)
	return &shown
}

func (p *process) supervisorVersion() string {
	if p.link == nil {
		return ""
	}
	return p.link.SupervisorVersion()
}

var anyEmail = regexp.MustCompile(`[\w.%+-]+@[\w-]+(\.[\w-]+)+`)

const hiddenEmail = "（メールアドレスは伏せました）"

func (p *process) accountHider(where talk.Place) func(string) string {
	if where == talk.OwnerDM {
		return func(text string) string { return text }
	}
	account := p.accountPattern()
	return func(text string) string { return account.ReplaceAllLiteralString(text, hiddenEmail) }
}

func (p *process) accountPattern() *regexp.Regexp {
	email, err := p.accountEmail()
	if err != nil {
		p.log.Warn("the account's email address is unknown, so every address in replies is hidden", "err", err)
	}
	if email == "" {
		return anyEmail
	}
	return regexp.MustCompile("(?i)" + regexp.QuoteMeta(email))
}
