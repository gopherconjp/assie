package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gopherconjp/assie/internal/app/handover"
)

type process struct {
	self      string
	copied    string
	link      *handover.Link
	startedAt time.Time
	sources   HealthSources

	accountEmail  func() (string, error)
	keepCheckouts func(ctx context.Context, dir string) ([]string, error)
}

func (p *process) binary() string { return cmp.Or(p.copied, p.self) }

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
