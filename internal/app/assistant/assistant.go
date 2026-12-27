package assistant

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/mcp"
)

type Chat interface {
	PostItem(ctx context.Context, it store.Item) (string, error)
	UpdateItem(ctx context.Context, it store.Item) error
	PostPlaceholder(ctx context.Context, it store.Item) (string, error)
	DeleteMessage(ctx context.Context, to talk.Place, messageID string) error
	PostQuestion(ctx context.Context, q store.Question) (string, error)
	UpdateQuestion(ctx context.Context, q store.Question) error
	PostMenu(ctx context.Context, text string) error
	PostPicker(ctx context.Context, p Picker) error
	UpdatePicker(ctx context.Context, messageID string, p Picker) error
	PostProposal(ctx context.Context, p Proposal) error
	UpdateProposal(ctx context.Context, messageID string, p Proposal) error
	LookUpPerson(ctx context.Context, userID string) (Person, error)
	FindPeople(ctx context.Context, name string) ([]Person, error)
	Send(ctx context.Context, to talk.Place, replyTo, text string) error
	Ack(ctx context.Context, to talk.Place, messageID string) error
	ShowTyping(ctx context.Context, to talk.Place) error
	Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error)
}

type Assistant struct { //nolint:structsize // 役割ごとに分ける予定
	cfg  *config.Config
	st   *store.Store
	llm  claude.Runner
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	notes          sharedfile.Notes
	routineFile    sharedfile.File
	principlesPath string
	jobs           chan func(context.Context)
	queue          msgQueue
	guestJobs      chan func(context.Context)
	guests         guestLimit
	accountEmail   func() (string, error)
	self           string
	startedAt      time.Time
	caughtUp       atomic.Bool
	turns          turns
	cards          cards
	questions      question.Book
	limit          int
	freshFails     int
	trigger        reflectTrigger
	materials      materialCommands
	pickers        pickers
	proposals      proposals
	permissions    permissionFile
	load           load
	link           *handover.Link
	copied         string
	keepCheckouts  func(ctx context.Context, dir string) ([]string, error)
	waiting        atomic.Int64
	running        atomic.Int64
	sources        HealthSources
}

func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, self string, log *slog.Logger) *Assistant {
	a := &Assistant{
		cfg:            cfg,
		st:             st,
		llm:            llm,
		chat:           chat,
		log:            log,
		now:            func() time.Time { return time.Now().Round(0) },
		notes:          sharedfile.Notes{File: sharedfile.File{Path: filepath.Join(cfg.StateDir, "notes.md")}},
		routineFile:    sharedfile.File{Path: cfg.RoutinesPath()},
		principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		jobs:           make(chan func(context.Context), 100),
		guestJobs:      make(chan func(context.Context), 100+cfg.Discord.Guests.Total),
		accountEmail:   claude.AccountEmail,
		self:           self,
		limit:          maxBatch,
		materials:      materialCommands{commands: cfg.ContextCommands, dir: cfg.Claude.Workdir},
		permissions:    permissionFile{path: cfg.Path, log: log, allowed: cfg.Claude.AllowedTools, mode: cfg.Claude.PermissionMode},
		keepCheckouts:  claude.KeepCheckouts,
	}
	a.questions = question.Book{
		Store:   st,
		Chat:    chat,
		Log:     log,
		Now:     func() time.Time { return a.now() },
		Board:   &cfg.Board,
		Syncing: &a.cards.syncing,
	}
	a.startedAt = a.now()
	return a
}

func (a *Assistant) RunUnder(link *handover.Link, copied string) { a.link, a.copied = link, copied }

func (a *Assistant) Recover(untilStop context.Context) error {
	if err := a.recoverRunning(); err != nil {
		return err
	}
	a.recoverAnswers(untilStop)
	return nil
}

func (a *Assistant) submit(untilStop context.Context, queue chan<- func(context.Context), job func(context.Context)) bool {
	if untilStop.Err() != nil || !a.load.enter() {
		return false
	}
	a.waiting.Add(1)
	counted := func(ctx context.Context) {
		defer a.load.exit()
		a.waiting.Add(-1)
		a.running.Add(1)
		defer a.running.Add(-1)
		job(ctx)
	}
	select {
	case queue <- counted:
		return true
	case <-untilStop.Done():
		a.waiting.Add(-1)
		a.load.exit()
		return false
	}
}

func (a *Assistant) work(untilStop, ctx context.Context, queue <-chan func(context.Context)) {
	for {
		select {
		case <-untilStop.Done():
			return
		case job := <-queue:
			job(ctx)
		}
	}
}

func (a *Assistant) Cursor(channelID string) string {
	var c string
	a.st.View(func(s store.State) { c = s.Cursors[channelID] })
	return c
}

func (a *Assistant) LastSeen() string {
	var last string
	a.st.View(func(s store.State) {
		for _, c := range s.Cursors {
			if store.CompareMessageIDs(last, c) < 0 {
				last = c
			}
		}
	})
	return last
}

func (a *Assistant) StartDMs(channelID, latest string) error {
	return a.st.Update(func(s *store.State) bool {
		if s.DMChannel == channelID {
			return false
		}
		s.DMChannel, s.DMCursor = channelID, latest
		return true
	})
}

func (a *Assistant) TakeDM(messageID string) bool {
	taken := false
	err := a.st.Update(func(s *store.State) bool {
		if store.CompareMessageIDs(s.DMCursor, messageID) < 0 {
			s.DMCursor, taken = messageID, true
		}
		return taken
	})
	if err != nil {
		a.log.Error("save dm cursor", "err", err)
	}
	return taken
}

const keepTaken = 100

func (a *Assistant) Take(id string) bool {
	taken := false
	err := a.st.Update(func(s *store.State) bool {
		if taken = !slices.Contains(s.Taken, id); taken {
			s.Taken = append(s.Taken, id)
			s.Taken = s.Taken[max(0, len(s.Taken)-keepTaken):]
		}
		return taken
	})
	if err != nil {
		a.log.Error("save what was taken", "err", err)
	}
	return taken
}

func (a *Assistant) SetCursor(channelID, messageID string) error {
	return a.st.Update(func(s *store.State) bool {
		return s.Advance(channelID, messageID)
	})
}

func (a *Assistant) Enqueue(evs ...store.Event) error {
	now := a.now()
	return a.st.Update(func(s *store.State) bool {
		changed := false
		for _, ev := range evs {
			if !s.Advance(ev.ChannelID, ev.ID) {
				continue
			}
			changed = true
			if strings.TrimSpace(ev.Content) != "" {
				ev.EnqueuedAt = now
				s.Inbox = append(s.Inbox, ev)
			}
		}
		return changed
	})
}

func (a *Assistant) principles() string {
	if b, err := os.ReadFile(a.principlesPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b)
	}
	return prompt.DefaultPrinciples
}

func (a *Assistant) AppendNote(line string) error {
	return a.notes.Append(line, a.now())
}

func (a *Assistant) purpose() string {
	if strings.TrimSpace(a.cfg.Purpose) != "" {
		return a.cfg.Purpose
	}
	return prompt.DefaultPurpose
}

func (a *Assistant) runAgent(ctx context.Context, text, resume string) (claude.Result, error) {
	return a.runTurn(ctx, &turn{}, nil, text, resume)
}

func (a *Assistant) runTurn(ctx context.Context, t *turn, live *claude.Live, text, resume string) (claude.Result, error) {
	if live == nil {
		var cancel context.CancelFunc
		timeout := a.cfg.Claude.Timeout
		if t.request.Place.Guest() {
			timeout = min(timeout, guestTimeout)
		}
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	allowed, mode := a.permissions.reload()
	model, _ := a.effective(settingModel, a.cfg.Claude.AgentModel)
	mode, _ = a.effective(settingMode, mode)
	req := claude.Request{
		Model:           model,
		AppendSystem:    prompt.AgentSystem(a.principles(), a.notes.Path, a.cfg.RoutinesPath(), a.self),
		Prompt:          text,
		AllowedTools:    a.agentTools(allowed),
		PermissionMode:  mode,
		Resume:          resume,
		Persist:         true,
		Dir:             a.cfg.Claude.Workdir,
		DisallowedTools: a.denyRules(),
		Env:             []string{query.TurnEnv + "=" + t.key},
		Live:            live,
	}
	if t.request.Place.Guest() {
		cleanUp, err := a.limitToGuest(&req, t.key)
		if err != nil {
			return claude.Result{}, err
		}
		defer cleanUp()
		return a.llm.Run(ctx, req)
	}
	if t.member() != "" {
		cleanUp, err := a.limitToMember(&req, allowed)
		if err != nil {
			return claude.Result{}, err
		}
		defer cleanUp()
	}
	servers := map[string]mcp.ServerCommand{}
	if live != nil {
		servers[DMMCPServer] = a.turnServer(DMMCPCommand, t.key)
		req.AllowedTools = append(req.AllowedTools, replyTool)
	}
	if a.cfg.Claude.AsksPermission() && a.self != "" {
		servers[permission.ServerName] = permission.MCPServer(cmp.Or(a.copied, a.self), a.cfg.PermissionSocket(), t.name())
		req.PermissionTool = permission.PromptTool
	}
	if len(servers) > 0 {
		req.MCPConfig = mcp.Config(servers)
	}
	if _, routine := t.now(); routine != "" {
		wrap, err := a.keepCheckouts(ctx, req.Dir)
		if err != nil {
			a.log.Warn("shared checkouts are not protected from routine", "name", routine, "err", err)
		}
		req.Wrap = wrap
	}
	return a.llm.Run(ctx, req)
}

func (a *Assistant) denyRules() []string {
	var rules []string
	for _, path := range []string{filepath.Join(a.cfg.StateDir, store.FileName), a.notes.Path, a.routineFile.Path} {
		rules = append(rules, "Edit(/"+filepath.ToSlash(path)+"*)")
	}
	if a.cfg.Path == "" {
		return rules
	}
	return append(rules, denyDir(filepath.Dir(a.cfg.Path))...)
}

func (a *Assistant) agentTools(allowed []string) []string {
	if a.self == "" {
		return allowed
	}
	return append(slices.Clone(allowed), "Bash("+a.self+" fetch *)")
}
