package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/clip"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/schedule"
	"github.com/gopherconjp/assie/internal/store"
)

type Chat interface {
	PostItem(ctx context.Context, it store.Item) (string, error)
	UpdateItem(ctx context.Context, it store.Item) error
	PostPlaceholder(ctx context.Context, it store.Item) (string, error)
	DeleteMessage(ctx context.Context, messageID string) error
	PostQuestion(ctx context.Context, q store.Question) (string, error)
	UpdateQuestion(ctx context.Context, q store.Question) error
	Send(ctx context.Context, channelID, replyTo, text string) error
	Ack(ctx context.Context, channelID, messageID string) error
	Typing(ctx context.Context, channelID string) error
	Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error)
}

type Action string

const (
	ActionApprove Action = "approve"
	ActionReject  Action = "reject"
	ActionAck     Action = "ack"
	ActionDismiss Action = "dismiss"
)

const (
	maxBatch       = 50
	maxBlamed      = 5
	keepClosed     = 7 * 24 * time.Hour
	recentClosed   = 3 * 24 * time.Hour
	maxMaterial    = 20000
	maxBackoff     = 5
	maxFreshFails  = 3
	maxSkipped     = 100
	stageTimeout   = 10 * time.Minute
	contextLimit   = 5
	contextTimeout = 30 * time.Second

	reflectCheckEvery = 2 * time.Second
	sweepEvery        = time.Minute
	routineCheckEvery = time.Minute
	materialTimeout   = 30 * time.Second
	materialWaitDelay = 5 * time.Second
)

type Agent struct {
	cfg  *config.Config
	st   *store.Store
	llm  claude.Runner
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	notesPath      string
	principlesPath string
	notesMu        sync.Mutex
	jobs           chan func(context.Context)
	convMu         sync.Mutex
	conv           map[string][]Msg
	self           string
	startedAt      time.Time
	talking        turn
	syncMu         sync.Mutex
	resendMu       sync.Mutex
	limit          int
	freshFails     int
	retryAt        time.Time

	pendMu sync.Mutex
	force  bool

	permMu      sync.Mutex
	permAllowed []string
	permMode    string
}

func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, log *slog.Logger) *Agent {
	a := &Agent{
		cfg:            cfg,
		st:             st,
		llm:            llm,
		chat:           chat,
		log:            log,
		now:            time.Now,
		startedAt:      time.Now(),
		notesPath:      filepath.Join(cfg.StateDir, "notes.md"),
		principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		jobs:           make(chan func(context.Context), 100),
		conv:           map[string][]Msg{},
		permAllowed:    cfg.Claude.AllowedTools,
		permMode:       cfg.Claude.PermissionMode,
		limit:          maxBatch,
	}
	if self, err := os.Executable(); err == nil {
		a.self = self
	}
	a.recoverRunning()
	a.recoverAnswers()
	return a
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
	tick := time.NewTicker(routineCheckEvery)
	defer tick.Stop()
	jctx := context.WithoutCancel(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.jobs:
			job(jctx)
		case <-tick.C:
			a.runRoutines(jctx)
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
	return a.st.Update(func(s *store.State) error {
		if !SnowflakeLess(s.Cursors[channelID], messageID) {
			return store.ErrNoChange
		}
		s.Cursors[channelID] = messageID
		return nil
	})
}

func (a *Agent) Enqueue(evs ...store.Event) error {
	now := a.now()
	return a.st.Update(func(s *store.State) error {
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
		if !changed {
			return store.ErrNoChange
		}
		return nil
	})
}

func (a *Agent) RequestReflect() {
	a.pendMu.Lock()
	a.force = true
	a.pendMu.Unlock()
}

func (a *Agent) makeAllDue() {
	a.retryAt = time.Time{}
	err := a.st.Update(func(s *store.State) error {
		for i := range s.Inbox {
			s.Inbox[i].EnqueuedAt, s.Inbox[i].RetryAt = time.Time{}, time.Time{}
		}
		return nil
	})
	if err != nil {
		a.log.Error("request reflect", "err", err)
	}
}

func (a *Agent) nextBatch(inbox []store.Event, now time.Time) (batch []store.Event, ready bool) {
	var fresh, retry []store.Event
	for _, ev := range inbox {
		if ev.Attempts == 0 {
			fresh = append(fresh, ev)
		} else if retry == nil && !now.Before(ev.RetryAt) {
			retry = []store.Event{ev}
		}
	}
	if n := len(fresh); n > 0 {
		ready = now.Sub(fresh[n-1].EnqueuedAt) >= a.cfg.Reflect.Quiet || now.Sub(fresh[0].EnqueuedAt) >= a.cfg.Reflect.MaxWait
	}
	if !ready && retry != nil {
		return retry, true
	}
	return fresh[:min(len(fresh), a.limit)], ready
}

func (a *Agent) shouldReflect() bool {
	a.pendMu.Lock()
	force := a.force
	a.force = false
	a.pendMu.Unlock()
	if force {
		a.makeAllDue()
	}
	now := a.now()
	var ready bool
	a.st.View(func(s store.State) { _, ready = a.nextBatch(s.Inbox, now) })
	return ready && !now.Before(a.retryAt)
}

func (a *Agent) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { a.work(ctx) })
	defer wg.Wait()
	tick := time.NewTicker(reflectCheckEvery)
	defer tick.Stop()
	sweepTimer := time.NewTimer(0)
	defer sweepTimer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweepTimer.C:
			a.sweep(ctx)
			sweepTimer.Reset(sweepEvery)
		case <-tick.C:
			if !a.shouldReflect() {
				continue
			}
			if err := a.Reflect(ctx); err != nil {
				a.log.Error("reflect", "err", err)
				if !errors.Is(err, errEvents) || a.freshFails >= maxFreshFails {
					a.retryAt = a.now().Add(a.cfg.Reflect.MaxWait)
				}
			}
		}
	}
}

func (a *Agent) sweep(ctx context.Context) {
	a.expireOpen()
	a.expireQuestions()
	a.SyncQuestions(ctx)
	a.syncItems(ctx)
	a.notifyRecovery(ctx)
}

func (a *Agent) expireOpen() {
	now := a.now()
	var expired []store.Item
	err := a.st.Update(func(s *store.State) error {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusOpen && now.Sub(it.CreatedAt) >= a.cfg.Board.ExpireAfter {
				it.Status, it.Result, it.UpdatedAt = store.StatusRejected, "反応なし", now
				expired = append(expired, *it)
			}
		}
		if len(expired) == 0 {
			return store.ErrNoChange
		}
		return nil
	})
	if err != nil {
		a.log.Error("expire items", "err", err)
		return
	}
	for _, it := range expired {
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ 反応なし", it.Kind, it.Title)); err != nil {
			a.log.Error("note", "err", err)
		}
	}
}

func (a *Agent) recoverRunning() {
	err := a.st.Update(func(s *store.State) error {
		changed := false
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = a.now()
				changed = true
			}
		}
		if !changed {
			return store.ErrNoChange
		}
		return nil
	})
	if err != nil {
		a.log.Error("recover running items", "err", err)
	}
}

func (a *Agent) principles() string {
	if b, err := os.ReadFile(a.principlesPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b)
	}
	return defaultPrinciples
}

func (a *Agent) notes() string {
	a.notesMu.Lock()
	b, err := os.ReadFile(a.notesPath)
	a.notesMu.Unlock()
	if err != nil {
		return ""
	}
	const head, tail = 4000, 8000
	r := []rune(string(b))
	if len(r) <= head+tail {
		return string(r)
	}
	return string(r[:head]) + "\n…（中略）…\n" + string(r[len(r)-tail:])
}

func (a *Agent) AppendNote(line string) error {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	f, err := os.OpenFile(a.notesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open notes: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat notes: %w", err)
	}
	if info.Size() == 0 {
		if _, err := f.WriteString("# 知見\n\n# 判定の記録\n\n"); err != nil {
			return fmt.Errorf("write notes: %w", err)
		}
	}
	_, err = fmt.Fprintf(f, "- %s %s\n", a.now().Format("01/02"), oneLine(line))
	if err != nil {
		return fmt.Errorf("write notes: %w", err)
	}
	return nil
}

func (a *Agent) purpose() string {
	if strings.TrimSpace(a.cfg.Purpose) != "" {
		return a.cfg.Purpose
	}
	return defaultPurpose
}

func boardFor(s store.State, now time.Time, withClosed bool) []store.Item {
	var out []store.Item
	for _, it := range s.Items {
		if !it.Closed() || (withClosed && now.Sub(it.UpdatedAt) <= recentClosed) {
			out = append(out, it)
		}
	}
	return out
}

var errEvents = errors.New("発言のせいで消化に失敗しました")

var probe = store.Event{ID: "1", ChannelName: "probe", AuthorName: "probe", Content: "おはようございます"}

func (a *Agent) Reflect(ctx context.Context) error {
	var batch []store.Event
	var bad []string
	var open, recent []store.Item
	now := a.now()
	a.st.View(func(s store.State) {
		batch, _ = a.nextBatch(s.Inbox, now)
		bad = slices.Clone(s.Skipped)
		for _, ev := range s.Inbox {
			if ev.Attempts > 0 {
				bad = append(bad, ev.ID)
			}
		}
		open = boardFor(s, now, false)
		recent = boardFor(s, now, true)
	})
	if len(batch) == 0 {
		return nil
	}
	notes := a.notes()
	read, err := a.readInContext(ctx, notes, open, bad, batch)
	if err != nil {
		return a.failed(ctx, err, batch, false, func(ctx context.Context) error {
			_, err := a.read(ctx, notes, open, nil, []store.Event{probe})
			return err
		})
	}
	tryReflector := func(ctx context.Context) error {
		_, err := a.reflect(ctx, notes, recent, []summarized{{Event: probe, Summary: probe.Content}})
		return err
	}
	var sums []summarized
	for _, ev := range batch {
		if r, ok := read[ev.ID]; ok && r.Relevant {
			sums = append(sums, summarized{Event: ev, Summary: r.Summary, Suggestion: r.Suggestion})
		}
	}
	if len(sums) > 0 {
		ops, err := a.reflect(ctx, notes, recent, sums)
		if err != nil {
			return a.failed(ctx, err, batch, true, tryReflector)
		}
		a.apply(ctx, ops)
		a.syncItems(ctx)
	}
	a.limit, a.freshFails = min(a.limit*2, maxBatch), 0
	if err := a.resolve(batch, func(s *store.State) {
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.Attempts > 0 && len(sums) > 0 {
				e.OthersPassed = true
			}
		}
	}); err != nil {
		return err
	}
	if len(sums) > 0 || a.reflectorPasses(ctx, tryReflector) {
		a.outageOver(ctx)
	}
	return nil
}

func (a *Agent) readInContext(ctx context.Context, notes string, open []store.Item, bad []string, batch []store.Event) (map[string]readEvent, error) {
	before := a.contextFor(ctx, batch)
	read, err := a.read(ctx, notes, open, before, batch)
	if err == nil {
		return read, nil
	}
	safe := slices.DeleteFunc(slices.Clone(before), func(e store.Event) bool {
		return batch[0].Attempts > 1 || slices.Contains(bad, e.ID)
	})
	if len(safe) == len(before) {
		return nil, err
	}
	return a.read(ctx, notes, open, safe, batch)
}

func (a *Agent) read(ctx context.Context, notes string, open []store.Item, before, batch []store.Event) (map[string]readEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, stageTimeout)
	defer cancel()
	res, err := a.llm.Run(ctx, claude.Request{
		Model:   a.cfg.Claude.ReaderModel,
		System:  readerSystem,
		Prompt:  readerPrompt(a.purpose(), notes, open, before, batch),
		Schema:  readerSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reader: %w", err)
	}
	var out readerOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reader: decode: %w", err)
	}
	m := make(map[string]readEvent, len(out.Events))
	for _, e := range out.Events {
		m[e.ID] = e
	}
	for _, ev := range batch {
		r := m[ev.ID]
		a.log.Info("read", "id", ev.ID, "where", where(ev), "relevant", r.Relevant, "summary", r.Summary)
	}
	return m, nil
}

func (a *Agent) contextFor(ctx context.Context, batch []store.Event) []store.Event {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	seen := map[string]bool{}
	var out []store.Event
	for _, ev := range batch {
		if seen[ev.ChannelID] {
			continue
		}
		seen[ev.ChannelID] = true
		evs, err := a.chat.Before(ctx, ev.ChannelID, ev.ID, contextLimit)
		if err != nil {
			a.log.Warn("reader context", "channel", ev.ChannelID, "err", err)
			continue
		}
		out = append(out, evs...)
	}
	return out
}

func (a *Agent) reflect(ctx context.Context, notes string, board []store.Item, sums []summarized) ([]op, error) {
	ctx, cancel := context.WithTimeout(ctx, stageTimeout)
	defer cancel()
	res, err := a.llm.Run(ctx, claude.Request{
		Model:   a.cfg.Claude.ReflectorModel,
		System:  reflectorSystem,
		Prompt:  reflectorPrompt(a.purpose(), notes, board, a.materials(ctx), sums),
		Schema:  reflectorSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reflector: %w", err)
	}
	var out reflectorOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reflector: decode: %w", err)
	}
	for _, o := range out.Ops {
		a.log.Info("reflect", "op", o.Op, "item", o.ItemID, "kind", o.Kind, "title", o.Title, "reason", o.Reason)
	}
	if len(out.Ops) == 0 {
		a.log.Info("reflect", "op", "none", "events", len(sums))
	}
	return out.Ops, nil
}

func (a *Agent) materials(ctx context.Context) map[string]string {
	out := make(map[string]string, len(a.cfg.ContextCommands))
	for _, cc := range a.cfg.ContextCommands {
		cctx, cancel := context.WithTimeout(ctx, materialTimeout)
		cmd := exec.CommandContext(cctx, cc.Run[0], cc.Run[1:]...)
		cmd.Dir = a.cfg.Claude.Workdir
		cmd.WaitDelay = materialWaitDelay
		b, err := cmd.Output()
		cancel()
		text := string(b)
		if err != nil {
			text = "（取得に失敗: " + err.Error() + "）"
		}
		out[cc.Name] = clip.CutAndMark(text, maxMaterial, "\n…（以下略）")
	}
	return out
}

func (a *Agent) apply(ctx context.Context, ops []op) {
	for _, o := range ops {
		o.Title = clip.Fit(o.Title, store.MaxTitle)
		o.Detail = clip.Fit(o.Detail, store.MaxDetail)
		o.Action = clip.Fit(o.Action, store.MaxAction)
		switch o.Op {
		case "add":
			a.addItem(o)
		case "update":
			a.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Closed() || it.Status == store.StatusRunning {
					return false
				}
				if o.Title != "" {
					it.Title = o.Title
				}
				if o.Detail != "" {
					it.Detail = o.Detail
				}
				it.Links = mergeLinks(it.Links, o.Links)
				return true
			})
		case "close":
			a.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Status != store.StatusOpen {
					return false
				}
				it.Status = store.StatusDone
				it.Result = "自動で閉じた: " + o.Reason
				return true
			})
		}
	}
}

func actionOf(kind store.Kind, action, title string) string {
	action = strings.TrimSpace(action)
	if action == "" && kind == store.KindTask {
		return title
	}
	return action
}

func (a *Agent) addItem(o op) {
	kind := store.Kind(o.Kind)
	if kind != store.KindTask && kind != store.KindDecide && kind != store.KindInfo {
		kind = store.KindInfo
	}
	o.Action = actionOf(kind, o.Action, o.Title)
	err := a.st.Update(func(s *store.State) error {
		s.AddItem(store.Item{Kind: kind, Title: o.Title, Detail: o.Detail, Action: o.Action, Links: mergeLinks(nil, o.Links)}, a.now())
		return nil
	})
	if err != nil {
		a.log.Error("add item", "err", err)
	}
}

func (a *Agent) syncItems(ctx context.Context) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	var todo []store.Item
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if (it.MessageID == "" && !it.Closed()) || (it.MessageID != "" && it.SyncedAt.Before(it.UpdatedAt)) || it.OldMessageID != "" {
				todo = append(todo, it)
			}
		}
	})
	for _, it := range todo {
		if _, err := a.syncItem(ctx, it); err != nil {
			a.log.Error("sync item message", "id", it.ID, "err", err)
		}
	}
}

func (a *Agent) syncItem(ctx context.Context, it store.Item) (store.Item, error) {
	var err error
	if it.OldMessageID != "" {
		if it, err = a.saveMessage(it.ID, func(*store.Item) {}); err != nil {
			return it, err
		}
	}
	msgID := it.MessageID
	if msgID == "" {
		msgID, err = a.chat.PostItem(ctx, it)
	} else if it.SyncedAt.Before(it.UpdatedAt) {
		err = a.chat.UpdateItem(ctx, it)
	}
	if err != nil {
		return it, err
	}
	it, err = a.saveMessage(it.ID, func(p *store.Item) { p.MessageID, p.SyncedAt = msgID, it.UpdatedAt })
	if err != nil || it.OldMessageID == "" {
		return it, err
	}
	if err := a.chat.DeleteMessage(ctx, it.OldMessageID); err != nil {
		a.log.Error("delete old item message", "id", it.ID, "err", err)
		return it, nil
	}
	return a.saveMessage(it.ID, func(p *store.Item) { p.OldMessageID = "" })
}

func (a *Agent) saveMessage(id int, fn func(*store.Item)) (store.Item, error) {
	it, _, err := a.editItem(id, func(p *store.Item) bool { fn(p); return true })
	if err != nil {
		return it, fmt.Errorf("save message id: %w", err)
	}
	return it, nil
}

func (a *Agent) item(id int) store.Item {
	var it store.Item
	a.st.View(func(s store.State) {
		if p := s.Item(id); p != nil {
			it = *p
		}
	})
	return it
}

func (a *Agent) changeItem(ctx context.Context, id int, fn func(*store.Item) bool) (store.Item, bool) {
	it, changed, err := a.updateItem(id, fn)
	if err != nil {
		a.log.Error("update item", "id", id, "err", err)
		return store.Item{}, false
	}
	if changed {
		a.syncItems(ctx)
	}
	return it, changed
}

func (a *Agent) updateItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	return a.editItem(id, func(p *store.Item) bool {
		if !fn(p) {
			return false
		}
		p.UpdatedAt = a.now()
		return true
	})
}

func (a *Agent) editItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	var it store.Item
	changed := false
	err := a.st.Update(func(s *store.State) error {
		p := s.Item(id)
		if p == nil || !fn(p) {
			return store.ErrNoChange
		}
		it, changed = *p, true
		return nil
	})
	return it, changed, err
}

func (a *Agent) failed(ctx context.Context, err error, batch []store.Event, reflector bool, try func(context.Context) error) error {
	if perr := try(ctx); perr != nil {
		if ctx.Err() == nil {
			a.outageFailed(ctx, perr, reflector)
		}
		return fmt.Errorf("%w（試しの発言も失敗: %w）", err, perr)
	}
	err = errors.Join(errEvents, err)
	if len(batch) > 1 {
		a.limit = len(batch) / 2
		return err
	}
	ev := batch[0]
	if ev.Attempts == 0 {
		a.freshFails++
	}
	if ev.OthersPassed && ev.Blamed+1 >= maxBlamed {
		msg := fmt.Sprintf("%d 回続けて消化に失敗した発言を飛ばしました。対応は要りません。\n%s", ev.Attempts+1, ev.Link)
		serr := a.chat.Send(ctx, "", "", msg)
		if serr == nil {
			a.log.Warn("skipped event", "link", ev.Link)
			return errors.Join(err, a.resolve(batch, func(s *store.State) {
				s.Skipped = append(s.Skipped, ev.ID)
				s.Skipped = s.Skipped[max(0, len(s.Skipped)-maxSkipped):]
			}))
		}
		err = errors.Join(err, fmt.Errorf("send skip notice: %w", serr))
	}
	return errors.Join(err, a.st.Update(func(s *store.State) error {
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.ID == ev.ID {
				if e.RetryAt = a.now().Round(0); e.Attempts > 0 {
					e.RetryAt = e.RetryAt.Add(a.cfg.Reflect.MaxWait << min(e.Attempts-1, maxBackoff))
				}
				if e.Attempts++; e.OthersPassed {
					e.Blamed++
				}
				e.OthersPassed = false
			}
		}
		return nil
	}))
}

func (a *Agent) resolve(batch []store.Event, then func(*store.State)) error {
	return a.st.Update(func(s *store.State) error {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool {
			return slices.ContainsFunc(batch, func(b store.Event) bool { return b.ID == e.ID })
		})
		then(s)
		s.Prune(a.now(), keepClosed)
		return nil
	})
}

func (a *Agent) Decide(ctx context.Context, id int, act Action, reason string) error {
	if ctx.Err() != nil {
		return errors.New("shutting down")
	}
	it, ok := a.changeItem(ctx, id, func(it *store.Item) bool {
		if !it.Actionable() {
			return false
		}
		switch act {
		case ActionApprove:
			it.Action = actionOf(it.Kind, it.Action, it.Title)
			if it.Kind == store.KindTask || it.Action != "" {
				it.Status = store.StatusRunning
			} else {
				it.Status = store.StatusDone
				it.Result = "承認"
			}
		case ActionReject:
			it.Status = store.StatusRejected
			it.Result = "しない"
			if reason != "" {
				it.Result += ": " + reason
			}
		case ActionAck:
			it.Status = store.StatusDone
			it.Result = "既読"
		case ActionDismiss:
			it.Status = store.StatusRejected
			it.Result = "不要"
		default:
			return false
		}
		return true
	})
	if !ok {
		return fmt.Errorf("item %d is not open", id)
	}
	if act != ActionAck {
		verdict := it.Result
		if act == ActionApprove {
			verdict = "する"
		}
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ %s", it.Kind, it.Title, verdict)); err != nil {
			a.log.Error("note", "err", err)
		}
	}
	if it.Status == store.StatusRunning && !a.submit(ctx, func(ctx context.Context) { a.execute(ctx, it) }) {
		return errors.New("shutting down")
	}
	return nil
}

func (a *Agent) execute(ctx context.Context, it store.Item) {
	res, err := a.runAgent(ctx, executePrompt(it), "")
	status, text := store.StatusDone, strings.TrimSpace(res.Text)
	if err != nil {
		status, text = store.StatusFailed, "実行に失敗しました: "+err.Error()
	}
	it, _ = a.changeItem(ctx, it.ID, func(p *store.Item) bool {
		p.Status = status
		p.Result = text
		return true
	})
	prefix := "反映しました: "
	if status == store.StatusFailed {
		prefix = ""
	}
	if err := a.chat.Send(ctx, "", it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}

func (a *Agent) runAgent(ctx context.Context, prompt, resume string) (claude.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Claude.Timeout)
	defer cancel()
	allowed, mode := a.permissions()
	req := claude.Request{
		Model:           a.cfg.Claude.AgentModel,
		AppendSystem:    agentSystem(a.principles(), a.notesPath, a.cfg.RoutinesPath(), a.self),
		Prompt:          prompt,
		AllowedTools:    a.agentTools(allowed),
		PermissionMode:  mode,
		Resume:          resume,
		Persist:         true,
		Dir:             a.cfg.Claude.Workdir,
		DisallowedTools: a.secretRules(),
	}
	if a.cfg.Claude.AsksPermission() && a.self != "" {
		req.MCPConfig = permission.MCPConfig(a.self, a.cfg.PermissionSocket())
		req.PermissionTool = permission.PromptTool
	}
	return a.llm.Run(ctx, req)
}

func (a *Agent) permissions() ([]string, string) {
	if a.cfg.Path == "" {
		return a.cfg.Claude.AllowedTools, a.cfg.Claude.PermissionMode
	}
	c, err := config.Load(a.cfg.Path)
	a.permMu.Lock()
	defer a.permMu.Unlock()
	if err != nil {
		a.log.Warn("reload config", "err", err)
	} else {
		a.permAllowed, a.permMode = c.Claude.AllowedTools, c.Claude.PermissionMode
	}
	return a.permAllowed, a.permMode
}

func (a *Agent) secretRules() []string {
	if a.cfg.Path == "" {
		return nil
	}
	dir := "/" + filepath.ToSlash(filepath.Dir(a.cfg.Path)) + "/**"
	return []string{"Read(" + dir + ")", "Edit(" + dir + ")"}
}

func (a *Agent) agentTools(allowed []string) []string {
	if a.self == "" {
		return allowed
	}
	return append(slices.Clone(allowed), "Bash("+a.self+" fetch *)")
}

func boardSummary(items []store.Item) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "- #%d [%s] %s", it.ID, StatusLabel(it.Status), it.Title)
		if it.Status == store.StatusFailed && it.Result != "" {
			fmt.Fprintf(&b, "（%s）", oneLine(it.Result))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func StatusLabel(s store.Status) string {
	switch s {
	case store.StatusOpen:
		return "あなたの番"
	case store.StatusRunning:
		return "進めています"
	case store.StatusFailed:
		return "失敗"
	case store.StatusDone:
		return "完了"
	case store.StatusRejected:
		return "しない"
	}
	return string(s)
}

func (a *Agent) runRoutines(ctx context.Context) {
	now := a.now()
	rs, skipped := a.routines()
	a.reportSkipped(ctx, skipped)
	for _, r := range rs {
		var last time.Time
		a.st.View(func(s store.State) { last = s.RoutineLast[r.Key()] })
		if !schedule.Due(schedule.Spec{Every: r.Every, At: r.At, Days: r.Days}, last, now) {
			continue
		}
		if err := a.st.Update(func(s *store.State) error { s.RoutineLast[r.Key()] = now; return nil }); err != nil {
			a.log.Error("routine", "name", r.Name, "err", err)
			continue
		}
		a.runRoutine(ctx, r.Routine)
	}
}

func (a *Agent) reportSkipped(ctx context.Context, skipped []error) {
	reasons := make([]string, len(skipped))
	for i, err := range skipped {
		reasons[i] = err.Error()
	}
	var known []string
	a.st.View(func(s store.State) { known = slices.Clone(s.RoutineSkip) })
	if slices.Equal(reasons, known) {
		return
	}
	var b strings.Builder
	for _, reason := range reasons {
		if i := slices.Index(known, reason); i >= 0 {
			known = slices.Delete(known, i, i+1)
			continue
		}
		a.log.Warn("skipped routine", "reason", reason)
		fmt.Fprintf(&b, "\n- %s", reason)
	}
	if b.Len() > 0 {
		if err := a.chat.Send(ctx, "", "", skippedNotice+b.String()); err != nil {
			a.log.Error("send skipped routines", "err", err)
			return
		}
	}
	if err := a.st.Update(func(s *store.State) error { s.RoutineSkip = reasons; return nil }); err != nil {
		a.log.Error("save skipped routines", "err", err)
	}
}

const skippedNotice = "書き方に誤りがあって動かしていないルーティンがあります。ほかのルーティンは動いています（routines.yaml を読めないときは、その中のものは全部止まります）。直すと次の1分から動きます（config.yaml の分は再起動のあと）。"

type registered struct {
	config.Routine
	source string
}

func (a *Agent) routines() ([]registered, []error) {
	rs := []registered{}
	var skipped []error
	add := func(list []config.Routine, source string) {
		for _, r := range list {
			if err := r.Validate(); err != nil {
				skipped = append(skipped, fmt.Errorf("%s: %w", source, err))
				continue
			}
			if slices.ContainsFunc(rs, func(c registered) bool { return c.Key() == r.Key() }) {
				skipped = append(skipped, fmt.Errorf("%s: routine %q: duplicate name and schedule", source, r.Name))
				continue
			}
			rs = append(rs, registered{Routine: r, source: source})
		}
	}
	add(a.cfg.Routines, "config.yaml")
	extra, err := config.LoadRoutines(a.cfg.RoutinesPath())
	if err != nil {
		skipped = append(skipped, err)
	}
	add(extra, "routines.yaml")
	return rs, skipped
}

func (a *Agent) runRoutine(ctx context.Context, r config.Routine) {
	a.talking.beginRoutine(r.Name)
	res, err := a.runAgent(ctx, routinePrompt(r.Name, r.Prompt, a.askedBy(r.Name)), "")
	a.talking.end()
	text := strings.TrimSpace(res.Text)
	if err != nil {
		text = "実行に失敗しました: " + err.Error()
	}
	if text == "" || text == noReport {
		return
	}
	if err := a.chat.Send(ctx, "", "", fmt.Sprintf("【%s】\n%s", r.Name, text)); err != nil {
		a.log.Error("routine send", "name", r.Name, "err", err)
	}
}

func mergeLinks(a, b []string) []string {
	out := slices.Clone(a)
	for _, l := range b {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func SnowflakeLess(a, b string) bool {
	return compareSnowflakes(a, b) < 0
}

func compareSnowflakes(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}
