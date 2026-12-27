package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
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
)

var errEvents = errors.New("発言のせいで消化に失敗しました")

var probe = store.Event{ID: "1", ChannelName: "probe", AuthorName: "probe", Content: "おはようございます"}

type digest struct {
	cfg   *config.Config
	st    *store.Store
	llm   claude.Runner
	chat  Chat
	log   *slog.Logger
	now   func() time.Time
	notes *sharedfile.Notes
	apply func(ctx context.Context, ops []prompt.Op)

	limit      int
	freshFails int
	trigger    reflectTrigger
	materials  materialCommands
}

func (d *digest) request() {
	d.trigger.request()
	d.makeAllDue()
}

func (d *digest) makeAllDue() {
	err := d.st.Update(func(s *store.State) bool {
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
		d.log.Error("request reflect", "err", err)
	}
}

func (d *digest) shouldReflect() bool {
	if d.trigger.takeRequest() {
		d.makeAllDue()
	}
	now := d.now()
	var ready bool
	d.st.View(func(s store.State) { _, ready = d.nextBatch(s.Inbox, now) })
	return ready && d.trigger.due(now)
}

func (d *digest) nextBatch(inbox []store.Event, now time.Time) (batch []store.Event, ready bool) {
	var fresh, retry []store.Event
	for _, ev := range inbox {
		if ev.Attempts == 0 {
			fresh = append(fresh, ev)
		} else if retry == nil && !now.Before(ev.RetryAt) {
			retry = []store.Event{ev}
		}
	}
	if n := len(fresh); n > 0 {
		ready = now.Sub(fresh[n-1].EnqueuedAt) >= d.cfg.Reflect.Quiet || now.Sub(fresh[0].EnqueuedAt) >= d.cfg.Reflect.MaxWait
	}
	if !ready && retry != nil {
		return retry, true
	}
	return fresh[:min(len(fresh), d.limit)], ready
}

func (d *digest) reflectIfDue(untilStop context.Context) {
	if !d.shouldReflect() {
		return
	}
	if err := d.run(untilStop); err != nil {
		d.log.Error("reflect", "err", err)
		if !errors.Is(err, errEvents) || d.keepsFailing() {
			d.trigger.waitUntil(d.now().Add(d.cfg.Reflect.MaxWait))
		}
	}
}

func (d *digest) run(untilStop context.Context) error {
	ctx := context.WithoutCancel(untilStop)
	var batch []store.Event
	var bad []string
	var open, recent []store.Item
	now := d.now()
	d.st.View(func(s store.State) {
		batch, _ = d.nextBatch(s.Inbox, now)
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
	notes := d.notes.Read()
	read, err := d.readInContext(untilStop, notes, open, bad, batch)
	if err != nil {
		return d.handleFailure(untilStop, ctx, err, batch, false, func() error {
			_, err := d.read(untilStop, notes, open, nil, []store.Event{probe})
			return err
		})
	}
	tryReflector := func() error {
		_, err := d.reflect(untilStop, notes, recent, []prompt.Summarized{{Event: probe, Summary: probe.Content}})
		return err
	}
	var sums []prompt.Summarized
	for _, ev := range batch {
		if r, ok := read[ev.ID]; ok && r.Relevant {
			sums = append(sums, prompt.Summarized{Event: ev, Summary: r.Summary, Suggestion: r.Suggestion})
		}
	}
	if len(sums) > 0 {
		ops, err := d.reflect(untilStop, notes, recent, sums)
		if err != nil {
			return d.handleFailure(untilStop, ctx, err, batch, true, tryReflector)
		}
		d.apply(ctx, ops)
	}
	d.onPass()
	if err := d.resolve(batch, func(s *store.State) {
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.Attempts > 0 && len(sums) > 0 {
				e.OthersPassed = true
			}
		}
	}); err != nil {
		return err
	}
	if len(sums) > 0 || d.reflectorPasses(untilStop, ctx, tryReflector) {
		d.endOutage(ctx)
	}
	return nil
}

func (d *digest) readInContext(untilStop context.Context, notes string, open []store.Item, bad []string, batch []store.Event) (map[string]prompt.ReadEvent, error) {
	before := d.contextFor(untilStop, batch)
	read, err := d.read(untilStop, notes, open, before, batch)
	if err == nil {
		return read, nil
	}
	safe := slices.DeleteFunc(slices.Clone(before), func(e store.Event) bool {
		return batch[0].Attempts > 1 || slices.Contains(bad, e.ID)
	})
	if len(safe) == len(before) {
		return nil, err
	}
	return d.read(untilStop, notes, open, safe, batch)
}

func (d *digest) read(untilStop context.Context, notes string, open []store.Item, before, batch []store.Event) (map[string]prompt.ReadEvent, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := d.llm.Run(untilStop, claude.Request{
		Model:   d.cfg.Claude.ReaderModel,
		System:  prompt.ReaderSystem,
		Prompt:  prompt.Reader(d.purpose(), notes, open, before, batch),
		Schema:  prompt.ReaderSchema(),
		NoTools: true,
		Dir:     d.cfg.StateDir,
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
		d.log.Info("read", "id", ev.ID, "where", prompt.Where(ev), "relevant", r.Relevant, "summary", r.Summary)
	}
	return m, nil
}

func (d *digest) contextFor(untilStop context.Context, batch []store.Event) []store.Event {
	untilStop, cancel := context.WithTimeout(untilStop, contextTimeout)
	defer cancel()
	seen := map[string]bool{}
	var out []store.Event
	for _, ev := range batch {
		if seen[ev.ChannelID] {
			continue
		}
		seen[ev.ChannelID] = true
		evs, err := d.chat.Before(untilStop, ev.ChannelID, ev.ID, contextLimit)
		if err != nil {
			d.log.Warn("reader context", "channel", ev.ChannelID, "err", err)
			continue
		}
		out = append(out, evs...)
	}
	return out
}

func (d *digest) reflect(untilStop context.Context, notes string, board []store.Item, sums []prompt.Summarized) ([]prompt.Op, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := d.llm.Run(untilStop, claude.Request{
		Model:   d.cfg.Claude.ReflectorModel,
		System:  prompt.ReflectorSystem,
		Prompt:  prompt.Reflector(d.purpose(), notes, board, d.materials.run(untilStop), sums),
		Schema:  prompt.ReflectorSchema(),
		NoTools: true,
		Dir:     d.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reflector: %w", err)
	}
	var out prompt.ReflectorOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reflector: decode: %w", err)
	}
	for _, o := range out.Ops {
		d.log.Info("reflect", "op", o.Op, "item", o.ItemID, "kind", o.Kind, "title", o.Title, "reason", o.Reason)
	}
	if len(out.Ops) == 0 {
		d.log.Info("reflect", "op", "none", "events", len(sums))
	}
	return out.Ops, nil
}

func (d *digest) handleFailure(untilStop, ctx context.Context, err error, batch []store.Event, reflector bool, try func() error) error {
	if perr := try(); perr != nil {
		if untilStop.Err() == nil {
			d.recordOutage(ctx, perr, reflector)
		}
		return fmt.Errorf("%w（試しの発言も失敗: %w）", err, perr)
	}
	err = errors.Join(errEvents, err)
	if len(batch) > 1 {
		d.onBatchFail(len(batch))
		return err
	}
	ev := batch[0]
	if ev.Attempts == 0 {
		d.onFreshFail()
	}
	if ev.OthersPassed && ev.Blamed+1 >= maxBlamed {
		msg := fmt.Sprintf("%d 回続けて消化に失敗した発言を飛ばしました。対応は要りません。\n%s", ev.Attempts+1, ev.Link)
		serr := d.chat.Send(ctx, talk.OwnerDM, "", msg)
		if serr == nil {
			d.log.Warn("skipped event", "link", ev.Link)
			return errors.Join(err, d.resolve(batch, func(s *store.State) {
				s.Skipped = append(s.Skipped, ev.ID)
				s.Skipped = s.Skipped[max(0, len(s.Skipped)-maxSkipped):]
			}))
		}
		err = errors.Join(err, fmt.Errorf("send skip notice: %w", serr))
	}
	return errors.Join(err, d.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.ID == ev.ID {
				if e.RetryAt = d.now(); e.Attempts > 0 {
					e.RetryAt = e.RetryAt.Add(d.cfg.Reflect.MaxWait << min(e.Attempts-1, maxBackoff))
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

func (d *digest) resolve(batch []store.Event, then func(*store.State)) error {
	return d.st.Update(func(s *store.State) bool {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool {
			return slices.ContainsFunc(batch, func(b store.Event) bool { return b.ID == e.ID })
		})
		then(s)
		s.Prune(d.now(), keepClosed)
		return true
	})
}

func (d *digest) purpose() string {
	if strings.TrimSpace(d.cfg.Purpose) != "" {
		return d.cfg.Purpose
	}
	return prompt.DefaultPurpose
}

func (d *digest) onBatchFail(size int) { d.limit = size / 2 }

func (d *digest) onFreshFail() { d.freshFails++ }

func (d *digest) keepsFailing() bool { return d.freshFails >= maxFreshFails }

func (d *digest) onPass() { d.limit, d.freshFails = min(d.limit*2, maxBatch), 0 }
