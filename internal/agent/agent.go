package agent

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/store"
)

type Chat interface {
	PostItem(ctx context.Context, it store.Item) (string, error)
	UpdateItem(ctx context.Context, it store.Item) error
	PostPlaceholder(ctx context.Context, it store.Item) (string, error)
	DeleteMessage(ctx context.Context, messageID string) error
	PostQuestion(ctx context.Context, q store.Question) (string, error)
	UpdateQuestion(ctx context.Context, q store.Question) error
	PostMenu(ctx context.Context, text string) error
	PostPicker(ctx context.Context, p Picker) error
	UpdatePicker(ctx context.Context, messageID string, p Picker) error
	Send(ctx context.Context, channelID, replyTo, text string) error
	Ack(ctx context.Context, channelID, messageID string) error
	Typing(ctx context.Context, channelID string) error
	Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error)
}

type Agent struct {
	cfg  *config.Config
	st   *store.Store
	llm  claude.Runner
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	notes          noteFile
	principlesPath string
	jobs           chan func(context.Context)
	convMu         sync.Mutex
	conv           map[string][]Msg
	self           string
	startedAt      time.Time
	turns          turns
	syncMu         sync.Mutex
	resendMu       sync.Mutex
	limit          int
	freshFails     int
	trigger        reflectTrigger
	materials      materialCommands
	pickers        pickers
	permissions    permissionFile
}

func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, self string, log *slog.Logger) *Agent {
	a := &Agent{
		cfg:            cfg,
		st:             st,
		llm:            llm,
		chat:           chat,
		log:            log,
		now:            time.Now,
		notes:          noteFile{path: filepath.Join(cfg.StateDir, "notes.md")},
		principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		jobs:           make(chan func(context.Context), 100),
		conv:           map[string][]Msg{},
		self:           self,
		limit:          maxBatch,
		materials:      materialCommands{commands: cfg.ContextCommands, dir: cfg.Claude.Workdir},
		permissions:    permissionFile{path: cfg.Path, log: log, allowed: cfg.Claude.AllowedTools, mode: cfg.Claude.PermissionMode},
	}
	a.startedAt = a.now()
	return a
}

func (a *Agent) Recover() error {
	if err := a.recoverRunning(); err != nil {
		return err
	}
	a.recoverAnswers()
	return nil
}

func (a *Agent) submit(ctx context.Context, job func(context.Context)) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case a.jobs <- job:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *Agent) work(ctx context.Context) {
	jctx := context.WithoutCancel(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.jobs:
			job(jctx)
		}
	}
}

func (a *Agent) Cursor(channelID string) string {
	var c string
	a.st.View(func(s store.State) { c = s.Cursors[channelID] })
	return c
}

func (a *Agent) LastSeen() string {
	var last string
	a.st.View(func(s store.State) {
		for _, c := range s.Cursors {
			if SnowflakeLess(last, c) {
				last = c
			}
		}
	})
	return last
}

func (a *Agent) SetCursor(channelID, messageID string) error {
	return a.st.Update(func(s *store.State) bool {
		if !SnowflakeLess(s.Cursors[channelID], messageID) {
			return false
		}
		s.Cursors[channelID] = messageID
		return true
	})
}

func (a *Agent) Enqueue(evs ...store.Event) error {
	now := a.now()
	return a.st.Update(func(s *store.State) bool {
		changed := false
		for _, ev := range evs {
			if !SnowflakeLess(s.Cursors[ev.ChannelID], ev.ID) {
				continue
			}
			s.Cursors[ev.ChannelID] = ev.ID
			changed = true
			if strings.TrimSpace(ev.Content) != "" {
				ev.EnqueuedAt = now
				s.Inbox = append(s.Inbox, ev)
			}
		}
		return changed
	})
}

func (a *Agent) principles() string {
	if b, err := os.ReadFile(a.principlesPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b)
	}
	return defaultPrinciples
}

func (a *Agent) AppendNote(line string) error {
	return a.notes.append(line, a.now)
}

func (a *Agent) purpose() string {
	if strings.TrimSpace(a.cfg.Purpose) != "" {
		return a.cfg.Purpose
	}
	return defaultPurpose
}

func (a *Agent) runAgent(ctx context.Context, prompt, resume string) (claude.Result, error) {
	return a.runTurn(ctx, &turn{}, prompt, resume)
}

func (a *Agent) runTurn(ctx context.Context, t *turn, prompt, resume string) (claude.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Claude.Timeout)
	defer cancel()
	allowed, mode := a.permissions.reload()
	model, _ := a.effective(settingModel, a.cfg.Claude.AgentModel)
	mode, _ = a.effective(settingMode, mode)
	req := claude.Request{
		Model:           model,
		AppendSystem:    agentSystem(a.principles(), a.notes.path, a.cfg.RoutinesPath(), a.self),
		Prompt:          prompt,
		AllowedTools:    a.agentTools(allowed),
		PermissionMode:  mode,
		Resume:          resume,
		Persist:         true,
		Dir:             a.cfg.Claude.Workdir,
		DisallowedTools: a.denyRules(),
		Env:             []string{TurnEnv + "=" + t.key},
	}
	if a.cfg.Claude.AsksPermission() && a.self != "" {
		req.MCPConfig = permission.MCPConfig(a.self, a.cfg.PermissionSocket(), t.name())
		req.PermissionTool = permission.PromptTool
	}
	return a.llm.Run(ctx, req)
}

func (a *Agent) denyRules() []string {
	rules := []string{"Edit(/" + filepath.ToSlash(filepath.Join(a.cfg.StateDir, store.FileName)) + "*)"}
	if a.cfg.Path == "" {
		return rules
	}
	dir := "/" + filepath.ToSlash(filepath.Dir(a.cfg.Path)) + "/**"
	return append(rules, "Read("+dir+")", "Edit("+dir+")")
}

func (a *Agent) agentTools(allowed []string) []string {
	if a.self == "" {
		return allowed
	}
	return append(slices.Clone(allowed), "Bash("+a.self+" fetch *)")
}

func SnowflakeLess(a, b string) bool {
	return compareSnowflakes(a, b) < 0
}

func compareSnowflakes(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}
