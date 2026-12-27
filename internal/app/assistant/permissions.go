package assistant

import (
	"context"
	"log/slog"
	"sync"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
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

type roomGivingAsker struct {
	a     *Assistant
	asker permission.Asker
}

func (r roomGivingAsker) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	if t, ok := r.a.turns.find(req.Turn); ok {
		defer r.a.jobs.giveRoomWhileAsking(t.lane)()
	}
	return r.asker.AskPermission(ctx, req)
}

func (a *Assistant) GiveRoomWhileAsking(asker permission.Asker) permission.Asker {
	return roomGivingAsker{a, asker}
}
