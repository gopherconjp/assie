package assistant

import (
	"context"
	"log/slog"
	"sync"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
)

type permissionFile struct {
	path string
	log  *slog.Logger

	mu      sync.Mutex
	allowed []string
	mode    string
}

func (p *permissionFile) reload() (allowed []string, mode string) {
	if p.path == "" {
		return p.last()
	}
	c, err := config.Load(p.path)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.log.Warn("reload config", "err", err)
	} else {
		p.allowed, p.mode = c.Claude.AllowedTools, c.Claude.PermissionMode
	}
	return p.allowed, p.mode
}

func (p *permissionFile) last() (allowed []string, mode string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.allowed, p.mode
}

type turnAsker struct {
	a     *Assistant
	asker permission.Asker
}

func (r turnAsker) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	var from workload.Lane
	if t, ok := r.a.talks.turns.find(req.Turn); ok {
		req.From, from = t.name, t.lane
	}
	to, _ := r.a.PermissionPlace(req.Turn, req.ToolName, req.Input)
	defer r.a.work.GiveRoomWhileAsking(from, to == talk.OwnerDM)()
	return r.asker.AskPermission(ctx, req)
}

func (a *Assistant) AskFromTurns(asker permission.Asker) permission.Asker {
	return turnAsker{a, asker}
}
