package assistant

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/digest"
	"github.com/gopherconjp/assie/internal/app/assistant/limit"
	"github.com/gopherconjp/assie/internal/app/assistant/member"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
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
	PostPicker(ctx context.Context, p setting.Picker) error
	UpdatePicker(ctx context.Context, messageID string, p setting.Picker) error
	member.Chat
	Send(ctx context.Context, to talk.Place, replyTo, text string) error
	Ack(ctx context.Context, to talk.Place, messageID string) error
	ShowTyping(ctx context.Context, to talk.Place) error
	Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error)
}

type Inbox interface {
	LastSeen() string
	Cursor(channelID string) string
	SetCursor(channelID, messageID string) error
	Enqueue(evs ...store.Event) error
	MarkBehind()
	MarkCaughtUp()
}

type OwnerActions interface {
	Accept() bool
	Release()
	Go(fn func())
	StartDMs(channelID, latest string) error
	TakeDM(messageID string) bool
	Take(id string) bool
	Converse(ctx context.Context, m Msg) error
	RequestReflect()
	Decide(ctx context.Context, id int, act board.Action, reason string) error
	Superseded(id int, messageID string) bool
	Answer(ctx context.Context, userID string, id int, messageID string, choice int) error
	SyncQuestions(ctx context.Context)
	AdmitGuest(ctx context.Context, m Msg) bool
	Requester(turn string) (userID string, running bool)
	PermissionPlace(turn, tool string, input []byte) (to talk.Place, requestID string)
	Pick(ctx context.Context, messageID, key string, n int) error
	IsMember(userID string) bool
	DecideMember(ctx context.Context, messageID, key string, accept bool) error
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
	digest    digest.Digest
	talks     talks
	settings  settings
	cards     cards
	questions questionBook
	routines  routines
}

type Machine interface {
	limit.Machine
	AccountEmail() (string, error)
	KeepCheckouts(ctx context.Context, dir string) ([]string, error)
}

func New(cfg *config.Config, st *store.Store, llm ai.Runner, machine Machine, chat Chat, self string, log *slog.Logger) *Assistant {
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
		process: process{log: log, self: self, accountEmail: machine.AccountEmail, keepCheckouts: machine.KeepCheckouts},
	}
	a.process.troubles = troubles{st: st, log: log, record: filepath.Join(cfg.StateDir, health.RecordName)}
	now := func() time.Time { return a.now() }
	a.cards = cards{board.Board{
		ExpireAfter: cfg.Board.ExpireAfter,
		Store:       st,
		Chat:        chat,
		Log:         log,
		Now:         now,
		Notes:       &a.files.notes,
	}}
	a.questions = questionBook{
		Store:    st,
		Chat:     chat,
		Log:      log,
		Now:      now,
		Board:    &cfg.Board,
		Syncing:  &a.cards.Syncing,
		ownerID:  cfg.Discord.OwnerID,
		guests:   &a.talks.guests,
		isMember: a.settings.roster.IsMember,
		hider:    a.process.accountHider,
		deliver:  a.talks.enqueueMsg,
	}
	a.agent = agent{
		cfg:      cfg.Agent(),
		llm:      llm,
		log:      log,
		files:    &a.files,
		process:  &a.process,
		settings: &a.settings.Settings,
		limits:   limit.Limits{Config: cfg.Limits(), Machine: machine, Self: self, Log: log, Account: a.process.accountPattern},
	}
	a.talks = talks{
		cfg:       cfg.Talks(),
		st:        st,
		chat:      chat,
		log:       log,
		work:      a.work,
		process:   &a.process,
		questions: &a.questions.Book,
		syncItems: a.cards.Sync,
		isMember:  a.settings.roster.IsMember,
		runTurn:   a.agent.runTurn,
		guests:    guestLimit{limits: cfg.Discord.Guests, now: now},
	}
	a.routines = routines{
		Fixed:     cfg.Routines,
		File:      &a.files.routines,
		Store:     st,
		Chat:      chat,
		Log:       log,
		Now:       now,
		Workload:  a.work,
		Run:       a.routines.run,
		turns:     &a.talks.turns,
		questions: &a.questions.Book,
		runTurn:   a.agent.runTurn,
	}
	a.settings = settings{
		Config:   cfg.Settings(),
		Store:    st,
		LLM:      llm,
		Chat:     chat,
		Log:      log,
		Start:    a.work.Start,
		OnSwitch: a.talks.queue.stopJoining,
		roster: member.Roster{
			Config:    cfg.Roster(),
			Store:     st,
			Chat:      chat,
			Log:       log,
			Start:     a.work.Start,
			TellOwner: func(ctx context.Context, text string) { a.talks.send(ctx, talk.OwnerDM, "", text) },
		},
	}
	a.digest = digest.Digest{
		Config: cfg.Digest(),
		Store:  st,
		LLM:    llm,
		Chat:   chat,
		Log:    log,
		Now:    now,
		Notes:  &a.files.notes,
		Board:  board.ItemsIn,
		Apply:  a.cards.Apply,
	}
	a.process.startedAt = a.now()
	return a
}

func (a *Assistant) RunUnder(link *handover.Link, copied string) {
	a.process.link, a.process.copied = link, copied
}

func (a *Assistant) Recover(untilStop context.Context) error {
	if err := a.cards.RecoverRunning(); err != nil {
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
