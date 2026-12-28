package assistant

import (
	"context"
	"log/slog"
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

type Assistant struct {
	cfg  *config.Config
	st   *store.Store
	llm  claude.Runner
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	files    files
	work     workload
	process  process
	digest   digest
	talks    talks
	guests   guestLimit
	settings settings
	posts    posts
	caughtUp atomic.Bool
}

type posts struct {
	cards     cards
	questions question.Book
}

func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, self string, log *slog.Logger) *Assistant {
	a := &Assistant{
		cfg:  cfg,
		st:   st,
		llm:  llm,
		chat: chat,
		log:  log,
		now:  func() time.Time { return time.Now().Round(0) },
		files: files{
			notes:          sharedfile.Notes{File: sharedfile.File{Path: filepath.Join(cfg.StateDir, "notes.md")}},
			routines:       sharedfile.File{Path: cfg.RoutinesPath()},
			principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		},
		work: workload{
			jobs:      make(chan func(context.Context), 100),
			guestJobs: make(chan func(context.Context), 100+cfg.Discord.Guests.Total),
		},
		process: process{self: self, accountEmail: claude.AccountEmail, keepCheckouts: claude.KeepCheckouts},
	}
	now := func() time.Time { return a.now() }
	a.posts.cards = cards{
		st:    st,
		chat:  chat,
		log:   log,
		now:   now,
		board: &cfg.Board,
		notes: &a.files.notes,
	}
	a.posts.questions = question.Book{
		Store:   st,
		Chat:    chat,
		Log:     log,
		Now:     now,
		Board:   &cfg.Board,
		Syncing: &a.posts.cards.syncing,
	}
	a.talks = talks{
		cfg:       cfg,
		st:        st,
		chat:      chat,
		log:       log,
		work:      &a.work,
		process:   &a.process,
		questions: &a.posts.questions,
		syncItems: a.posts.cards.syncItems,
		isMember:  a.IsMember,
		runTurn:   a.runTurn,
	}
	a.settings = settings{
		cfg:         cfg,
		st:          st,
		llm:         llm,
		chat:        chat,
		log:         log,
		onSwitch:    a.talks.queue.stopJoining,
		permissions: permissionFile{path: cfg.Path, log: log, allowed: cfg.Claude.AllowedTools, mode: cfg.Claude.PermissionMode},
		roster:      roster{cfg: &cfg.Discord, st: st},
	}
	a.digest = digest{
		cfg:       cfg,
		st:        st,
		llm:       llm,
		chat:      chat,
		log:       log,
		now:       now,
		notes:     &a.files.notes,
		apply:     a.posts.cards.apply,
		limit:     maxBatch,
		materials: materialCommands{commands: cfg.ContextCommands, dir: cfg.Claude.Workdir},
	}
	a.process.startedAt = a.now()
	return a
}

func (a *Assistant) RunUnder(link *handover.Link, copied string) {
	a.process.link, a.process.copied = link, copied
}

func (a *Assistant) Recover(untilStop context.Context) error {
	if err := a.posts.cards.recoverRunning(); err != nil {
		return err
	}
	a.talks.recoverAnswers(untilStop)
	return nil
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
	allowed, mode := a.settings.permissions.reload()
	model, _ := a.settings.effective(settingModel, a.cfg.Claude.AgentModel)
	mode, _ = a.settings.effective(settingMode, mode)
	req := claude.Request{
		Model:           model,
		AppendSystem:    prompt.AgentSystem(a.files.principles(), a.files.notes.Path, a.cfg.RoutinesPath(), a.process.self),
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
		cleanUp, err := a.limitToMember(&req)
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
	if a.cfg.Claude.AsksPermission() && a.process.self != "" {
		servers[permission.ServerName] = permission.MCPServer(a.process.binary(), a.cfg.PermissionSocket(), t.name())
		req.PermissionTool = permission.PromptTool
	}
	if len(servers) > 0 {
		req.MCPConfig = mcp.Config(servers)
	}
	if _, routine := t.now(); routine != "" {
		wrap, err := a.process.keepCheckouts(ctx, req.Dir)
		if err != nil {
			a.log.Warn("shared checkouts are not protected from routine", "name", routine, "err", err)
		}
		req.Wrap = wrap
	}
	return a.llm.Run(ctx, req)
}

func (a *Assistant) denyRules() []string {
	var rules []string
	for _, path := range []string{filepath.Join(a.cfg.StateDir, store.FileName), a.files.notes.Path, a.files.routines.Path} {
		rules = append(rules, denyEdit(path))
	}
	if a.cfg.Path == "" {
		return rules
	}
	return append(rules, denyDir(filepath.Dir(a.cfg.Path))...)
}

func (a *Assistant) agentTools(allowed []string) []string {
	if a.process.self == "" {
		return allowed
	}
	return append(slices.Clone(allowed), "Bash("+a.process.self+" fetch *)")
}
