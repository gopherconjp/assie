package assistant

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/mcp"
)

type agentConfig struct {
	bin            string
	workdir        string
	timeout        time.Duration
	asksPermission bool
	configFile     string
	paths          config.Paths
}

func newAgentConfig(cfg *config.Config) agentConfig {
	return agentConfig{
		bin:            cfg.Claude.Bin,
		workdir:        cfg.Claude.Workdir,
		timeout:        cfg.Claude.Timeout,
		asksPermission: cfg.Claude.AsksPermission(),
		configFile:     cfg.Path,
		paths:          cfg.Paths,
	}
}

type agent struct {
	cfg      agentConfig
	llm      claude.Runner
	log      *slog.Logger
	files    *files
	process  *process
	settings *settings
}

func (ag *agent) run(ctx context.Context, text string) (claude.Result, error) {
	return ag.runTurn(ctx, &turn{}, nil, text, "")
}

func (ag *agent) runTurn(ctx context.Context, t *turn, live *claude.Live, text, resume string) (claude.Result, error) {
	if live == nil {
		var cancel context.CancelFunc
		timeout := ag.cfg.timeout
		if t.request.Place.Guest() {
			timeout = min(timeout, guestTimeout)
		}
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	use := ag.settings.reload()
	req := claude.Request{
		Model:           use.model,
		AppendSystem:    prompt.AgentSystem(ag.files.principles(), ag.files.notes.Path, ag.files.routines.Path, ag.process.self),
		Prompt:          text,
		AllowedTools:    ag.tools(use.allowed),
		PermissionMode:  use.mode,
		Resume:          resume,
		Persist:         true,
		Dir:             ag.cfg.workdir,
		DisallowedTools: ag.denyRules(),
		Env:             []string{query.TurnEnv + "=" + t.key},
		Live:            live,
	}
	if t.request.Place.Guest() {
		cleanUp, err := ag.limitToGuest(&req, t.key)
		if err != nil {
			return claude.Result{}, err
		}
		defer cleanUp()
		return ag.llm.Run(ctx, req)
	}
	if t.member() != "" {
		cleanUp, err := ag.limitToMember(&req)
		if err != nil {
			return claude.Result{}, err
		}
		defer cleanUp()
	}
	servers := map[string]mcp.ServerCommand{}
	if live != nil {
		servers[DMMCPServer] = ag.turnServer(DMMCPCommand, t.key)
		req.AllowedTools = append(req.AllowedTools, replyTool)
	}
	if ag.cfg.asksPermission && ag.process.self != "" {
		servers[permission.ServerName] = permission.MCPServer(ag.process.binary(), ag.cfg.paths.PermissionSocket(), t.name())
		req.PermissionTool = permission.PromptTool
	}
	if len(servers) > 0 {
		req.MCPConfig = mcp.Config(servers)
	}
	if _, routine := t.now(); routine != "" {
		wrap, err := ag.process.keepCheckouts(ctx, req.Dir)
		if err != nil {
			ag.log.Warn("shared checkouts are not protected from routine", "name", routine, "err", err)
		}
		req.Wrap = wrap
	}
	return ag.llm.Run(ctx, req)
}

func (ag *agent) denyRules() []string {
	var rules []string
	for _, path := range []string{filepath.Join(ag.cfg.paths.StateDir, store.FileName), ag.files.notes.Path, ag.files.routines.Path} {
		rules = append(rules, denyEdit(path))
	}
	if ag.cfg.configFile == "" {
		return rules
	}
	return append(rules, denyDir(filepath.Dir(ag.cfg.configFile))...)
}

func (ag *agent) tools(allowed []string) []string {
	if ag.process.self == "" {
		return allowed
	}
	return append(slices.Clone(allowed), "Bash("+ag.process.self+" fetch *)")
}
