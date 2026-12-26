package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	maxBatch       = 50
	maxBlamed      = 5
	keepClosed     = 7 * 24 * time.Hour
	maxBackoff     = 5
	maxFreshFails  = 3
	maxSkipped     = 100
	stageTimeout   = 10 * time.Minute
	contextLimit   = 5
	contextTimeout = 30 * time.Second

	reflectCheckEvery = 2 * time.Second
	sweepEvery        = time.Minute
)

func (a *Assistant) RequestReflect() {
	a.digest.trigger.request()
	a.makeAllDue()
}

func (a *Assistant) makeAllDue() {
	err := a.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Inbox {
			if e := &s.Inbox[i]; !e.EnqueuedAt.IsZero() || !e.RetryAt.IsZero() {
				e.EnqueuedAt, e.RetryAt = time.Time{}, time.Time{}
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		a.log.Error("request reflect", "err", err)
	}
}

func (a *Assistant) nextBatch(inbox []store.Event, now time.Time) (batch []store.Event, ready bool) {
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
	return fresh[:min(len(fresh), a.digest.limit)], ready
}

func (a *Assistant) shouldReflect() bool {
	if a.digest.trigger.takeRequest() {
		a.makeAllDue()
	}
	now := a.now()
	var ready bool
	a.st.View(func(s store.State) { _, ready = a.nextBatch(s.Inbox, now) })
	return ready && a.digest.trigger.due(now)
}

func (a *Assistant) Run(untilStop context.Context) {
	ctx := context.WithoutCancel(untilStop)
	defer a.keepAlive(ctx)()
	var wg sync.WaitGroup
	wg.Go(func() { a.work.run(untilStop, ctx, a.work.jobs) })
	wg.Go(func() { a.work.run(untilStop, ctx, a.work.guestJobs) })
	wg.Go(func() { a.workRoutines(untilStop, ctx) })
	defer wg.Wait()
	tick := time.NewTicker(reflectCheckEvery)
	defer tick.Stop()
	sweepTimer := time.NewTimer(0)
	defer sweepTimer.Stop()
	for {
		select {
		case <-untilStop.Done():
			return
		case <-sweepTimer.C:
			a.work.load.runWithin(func() { a.sweep(ctx) })
			sweepTimer.Reset(sweepEvery)
		case <-tick.C:
			a.work.load.runWithin(func() { a.reflectIfDue(untilStop) })
		}
	}
}

func (a *Assistant) reflectIfDue(untilStop context.Context) {
	if !a.shouldReflect() {
		return
	}
	if err := a.Reflect(untilStop); err != nil {
		a.log.Error("reflect", "err", err)
		if !errors.Is(err, errEvents) || a.digest.freshFails >= maxFreshFails {
			a.digest.trigger.waitUntil(a.now().Add(a.cfg.Reflect.MaxWait))
		}
	}
}

func (a *Assistant) sweep(ctx context.Context) {
	if err := a.st.Flush(); err != nil {
		a.log.Error("save state", "err", err)
	}
	a.expireOpen()
	a.posts.questions.Expire()
	a.posts.questions.Sync(ctx)
	a.syncItems(ctx)
	a.notifyRecovery(ctx)
}

var errEvents = errors.New("発言のせいで消化に失敗しました")

var probe = store.Event{ID: "1", ChannelName: "probe", AuthorName: "probe", Content: "おはようございます"}

func (a *Assistant) Reflect(untilStop context.Context) error {
	ctx := context.WithoutCancel(untilStop)
	var batch []store.Event
	var bad []string
	var open, recent []store.Item
	now := a.now()
	a.st.View(func(s store.State) {
		batch, _ = a.nextBatch(s.Inbox, now)
		bad = s.Skipped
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
	notes := a.files.notes.Read()
	read, err := a.readInContext(untilStop, notes, open, bad, batch)
	if err != nil {
		return a.handleFailure(untilStop, ctx, err, batch, false, func() error {
			_, err := a.read(untilStop, notes, open, nil, []store.Event{probe})
			return err
		})
	}
	tryReflector := func() error {
		_, err := a.reflect(untilStop, notes, recent, []prompt.Summarized{{Event: probe, Summary: probe.Content}})
		return err
	}
	var sums []prompt.Summarized
	for _, ev := range batch {
		if r, ok := read[ev.ID]; ok && r.Relevant {
			sums = append(sums, prompt.Summarized{Event: ev, Summary: r.Summary, Suggestion: r.Suggestion})
		}
	}
	if len(sums) > 0 {
		ops, err := a.reflect(untilStop, notes, recent, sums)
		if err != nil {
			return a.handleFailure(untilStop, ctx, err, batch, true, tryReflector)
		}
		a.apply(ctx, ops)
		a.syncItems(ctx)
	}
	a.digest.onPass()
	if err := a.resolve(batch, func(s *store.State) {
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.Attempts > 0 && len(sums) > 0 {
				e.OthersPassed = true
			}
		}
	}); err != nil {
		return err
	}
	if len(sums) > 0 || a.reflectorPasses(untilStop, ctx, tryReflector) {
		a.endOutage(ctx)
	}
	return nil
}

func (a *Assistant) readInContext(untilStop context.Context, notes string, open []store.Item, bad []string, batch []store.Event) (map[string]prompt.ReadEvent, error) {
	before := a.contextFor(untilStop, batch)
	read, err := a.read(untilStop, notes, open, before, batch)
	if err == nil {
		return read, nil
	}
	safe := slices.DeleteFunc(slices.Clone(before), func(e store.Event) bool {
		return batch[0].Attempts > 1 || slices.Contains(bad, e.ID)
	})
	if len(safe) == len(before) {
		return nil, err
	}
	return a.read(untilStop, notes, open, safe, batch)
}

func (a *Assistant) read(untilStop context.Context, notes string, open []store.Item, before, batch []store.Event) (map[string]prompt.ReadEvent, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := a.llm.Run(untilStop, claude.Request{
		Model:   a.cfg.Claude.ReaderModel,
		System:  prompt.ReaderSystem,
		Prompt:  prompt.Reader(a.purpose(), notes, open, before, batch),
		Schema:  prompt.ReaderSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reader: %w", err)
	}
	var out prompt.ReaderOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reader: decode: %w", err)
	}
	m := make(map[string]prompt.ReadEvent, len(out.Events))
	for _, e := range out.Events {
		m[e.ID] = e
	}
	for _, ev := range batch {
		r := m[ev.ID]
		a.log.Info("read", "id", ev.ID, "where", prompt.Where(ev), "relevant", r.Relevant, "summary", r.Summary)
	}
	return m, nil
}

func (a *Assistant) contextFor(untilStop context.Context, batch []store.Event) []store.Event {
	untilStop, cancel := context.WithTimeout(untilStop, contextTimeout)
	defer cancel()
	seen := map[string]bool{}
	var out []store.Event
	for _, ev := range batch {
		if seen[ev.ChannelID] {
			continue
		}
		seen[ev.ChannelID] = true
		evs, err := a.chat.Before(untilStop, ev.ChannelID, ev.ID, contextLimit)
		if err != nil {
			a.log.Warn("reader context", "channel", ev.ChannelID, "err", err)
			continue
		}
		out = append(out, evs...)
	}
	return out
}

func (a *Assistant) reflect(untilStop context.Context, notes string, board []store.Item, sums []prompt.Summarized) ([]prompt.Op, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := a.llm.Run(untilStop, claude.Request{
		Model:   a.cfg.Claude.ReflectorModel,
		System:  prompt.ReflectorSystem,
		Prompt:  prompt.Reflector(a.purpose(), notes, board, a.digest.materials.run(untilStop), sums),
		Schema:  prompt.ReflectorSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reflector: %w", err)
	}
	var out prompt.ReflectorOutput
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

func (a *Assistant) handleFailure(untilStop, ctx context.Context, err error, batch []store.Event, reflector bool, try func() error) error {
	if perr := try(); perr != nil {
		if untilStop.Err() == nil {
			a.recordOutage(ctx, perr, reflector)
		}
		return fmt.Errorf("%w（試しの発言も失敗: %w）", err, perr)
	}
	err = errors.Join(errEvents, err)
	if len(batch) > 1 {
		a.digest.limit = len(batch) / 2
		return err
	}
	ev := batch[0]
	if ev.Attempts == 0 {
		a.digest.freshFails++
	}
	if ev.OthersPassed && ev.Blamed+1 >= maxBlamed {
		msg := fmt.Sprintf("%d 回続けて消化に失敗した発言を飛ばしました。対応は要りません。\n%s", ev.Attempts+1, ev.Link)
		serr := a.chat.Send(ctx, talk.OwnerDM, "", msg)
		if serr == nil {
			a.log.Warn("skipped event", "link", ev.Link)
			return errors.Join(err, a.resolve(batch, func(s *store.State) {
				s.Skipped = append(s.Skipped, ev.ID)
				s.Skipped = s.Skipped[max(0, len(s.Skipped)-maxSkipped):]
			}))
		}
		err = errors.Join(err, fmt.Errorf("send skip notice: %w", serr))
	}
	return errors.Join(err, a.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.ID == ev.ID {
				if e.RetryAt = a.now(); e.Attempts > 0 {
					e.RetryAt = e.RetryAt.Add(a.cfg.Reflect.MaxWait << min(e.Attempts-1, maxBackoff))
				}
				if e.Attempts++; e.OthersPassed {
					e.Blamed++
				}
				e.OthersPassed = false
				changed = true
			}
		}
		return changed
	}))
}

func (a *Assistant) resolve(batch []store.Event, then func(*store.State)) error {
	return a.st.Update(func(s *store.State) bool {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool {
			return slices.ContainsFunc(batch, func(b store.Event) bool { return b.ID == e.ID })
		})
		then(s)
		s.Prune(a.now(), keepClosed)
		return true
	})
}
