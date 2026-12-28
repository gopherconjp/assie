package assistant

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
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
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	files     files
	work      *workload.Workload
	process   process
	agent     agent
	digest    digest
	talks     talks
	settings  settings
	cards     cards
	questions questionBook
	routines  routines
}

func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, self string, log *slog.Logger) *Assistant {
	a := &Assistant{
		cfg:  cfg,
		st:   st,
		chat: chat,
		log:  log,
		now:  func() time.Time { return time.Now().Round(0) },
		files: files{
			notes:          sharedfile.Notes{File: sharedfile.File{Path: filepath.Join(cfg.StateDir, "notes.md")}},
			routines:       sharedfile.File{Path: cfg.RoutinesPath()},
			principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		},
		work:    workload.New(cfg.Claude.Parallel),
		process: process{log: log, self: self, accountEmail: claude.AccountEmail, keepCheckouts: claude.KeepCheckouts},
	}
	a.process.troubles = troubles{st: st, log: log, record: filepath.Join(cfg.StateDir, health.RecordName)}
	now := func() time.Time { return a.now() }
	a.cards = cards{
		st:    st,
		chat:  chat,
		log:   log,
		now:   now,
		board: &cfg.Board,
		notes: &a.files.notes,
	}
	a.questions = questionBook{
		Store:    st,
		Chat:     chat,
		Log:      log,
		Now:      now,
		Board:    &cfg.Board,
		Syncing:  &a.cards.syncing,
		ownerID:  cfg.Discord.OwnerID,
		guests:   &a.talks.guests,
		isMember: a.settings.roster.isMember,
		hider:    a.process.accountHider,
		deliver:  a.talks.enqueueMsg,
	}
	a.agent = agent{
		cfg:      cfg.Agent(),
		llm:      llm,
		log:      log,
		files:    &a.files,
		process:  &a.process,
		settings: &a.settings,
	}
	a.talks = talks{
		cfg:       cfg.Talks(),
		st:        st,
		chat:      chat,
		log:       log,
		work:      a.work,
		process:   &a.process,
		questions: &a.questions.Book,
		syncItems: a.cards.syncItems,
		isMember:  a.settings.roster.isMember,
		runTurn:   a.agent.runTurn,
		guests:    guestLimit{limits: cfg.Discord.Guests, now: now},
	}
	a.routines = routines{
		fixed:     cfg.Routines,
		file:      &a.files.routines,
		st:        st,
		chat:      chat,
		log:       log,
		now:       now,
		workload:  a.work,
		turns:     &a.talks.turns,
		questions: &a.questions.Book,
		runTurn:   a.agent.runTurn,
	}
	a.settings = settings{
		cfg:         cfg.Settings(),
		st:          st,
		llm:         llm,
		chat:        chat,
		log:         log,
		onSwitch:    a.talks.queue.stopJoining,
		permissions: permissionFile{path: cfg.Path, log: log, allowed: cfg.Claude.AllowedTools, mode: cfg.Claude.PermissionMode},
		roster:      roster{cfg: cfg.Roster(), st: st, chat: chat, log: log, start: a.work.Start, send: a.talks.send},
	}
	a.digest = digest{
		cfg:       cfg.Digest(),
		st:        st,
		llm:       llm,
		chat:      chat,
		log:       log,
		now:       now,
		notes:     &a.files.notes,
		apply:     a.cards.apply,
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
	if err := a.cards.recoverRunning(); err != nil {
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
