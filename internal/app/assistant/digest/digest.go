package digest

import (
	"cmp"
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

type Chat interface {
	Send(ctx context.Context, to talk.Place, replyTo, text string) error
	Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error)
}

type Digest struct {
	Config config.Digest
	Store  *store.Store
	LLM    claude.Runner
	Chat   Chat
	Log    *slog.Logger
	Now    func() time.Time
	Notes  *sharedfile.Notes
	Board  func(s store.State, now time.Time, withClosed bool) []store.Item
	Apply  func(ctx context.Context, ops []prompt.Op)

	narrowed   int
	freshFails int
	trigger    reflectTrigger
}

func (d *Digest) Request() {
	d.trigger.request()
	d.makeAllDue()
}

func (d *Digest) makeAllDue() {
	err := d.Store.Update(func(s *store.State) bool {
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
		d.Log.Error("request reflect", "err", err)
	}
}

func (d *Digest) shouldReflect() bool {
	if d.trigger.takeRequest() {
		d.makeAllDue()
	}
	now := d.Now()
	var ready bool
	d.Store.View(func(s store.State) { _, ready = d.nextBatch(s.Inbox, now) })
	return ready && d.trigger.due(now)
}

func (d *Digest) nextBatch(inbox []store.Event, now time.Time) (batch []store.Event, ready bool) {
	var fresh, retry []store.Event
	for _, ev := range inbox {
		if ev.Attempts == 0 {
			fresh = append(fresh, ev)
		} else if retry == nil && !now.Before(ev.RetryAt) {
			retry = []store.Event{ev}
		}
	}
	if n := len(fresh); n > 0 {
		ready = now.Sub(fresh[n-1].EnqueuedAt) >= d.Config.Quiet || now.Sub(fresh[0].EnqueuedAt) >= d.Config.MaxWait
	}
	if !ready && retry != nil {
		return retry, true
	}
	return fresh[:min(len(fresh), d.limit())], ready
}

func (d *Digest) ReflectIfDue(untilStop context.Context) {
	if !d.shouldReflect() {
		return
	}
	if err := d.Run(untilStop); err != nil {
		d.Log.Error("reflect", "err", err)
		if !errors.Is(err, errEvents) || d.keepsFailing() {
			d.trigger.waitUntil(d.Now().Add(d.Config.MaxWait))
		}
	}
}

func (d *Digest) Run(untilStop context.Context) error {
	ctx := context.WithoutCancel(untilStop)
	var batch []store.Event
	var bad []string
	var open, recent []store.Item
	now := d.Now()
	d.Store.View(func(s store.State) {
		batch, _ = d.nextBatch(s.Inbox, now)
		bad = s.Skipped
		for _, ev := range s.Inbox {
			if ev.Attempts > 0 {
				bad = append(bad, ev.ID)
			}
		}
		open = d.Board(s, now, false)
		recent = d.Board(s, now, true)
	})
	if len(batch) == 0 {
		return nil
	}
	notes := d.Notes.Read()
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
		d.Apply(ctx, ops)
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

func (d *Digest) readInContext(untilStop context.Context, notes string, open []store.Item, bad []string, batch []store.Event) (map[string]prompt.ReadEvent, error) {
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

func (d *Digest) read(untilStop context.Context, notes string, open []store.Item, before, batch []store.Event) (map[string]prompt.ReadEvent, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := d.LLM.Run(untilStop, claude.Request{
		Model:   d.Config.ReaderModel,
		System:  prompt.ReaderSystem,
		Prompt:  prompt.Reader(d.purpose(), notes, open, before, batch),
		Schema:  prompt.ReaderSchema(),
		NoTools: true,
		Dir:     d.Config.StateDir,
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
		d.Log.Info("read", "id", ev.ID, "where", prompt.Where(ev), "relevant", r.Relevant, "summary", r.Summary)
	}
	return m, nil
}

func (d *Digest) contextFor(untilStop context.Context, batch []store.Event) []store.Event {
	untilStop, cancel := context.WithTimeout(untilStop, contextTimeout)
	defer cancel()
	seen := map[string]bool{}
	var out []store.Event
	for _, ev := range batch {
		if seen[ev.ChannelID] {
			continue
		}
		seen[ev.ChannelID] = true
		evs, err := d.Chat.Before(untilStop, ev.ChannelID, ev.ID, contextLimit)
		if err != nil {
			d.Log.Warn("reader context", "channel", ev.ChannelID, "err", err)
			continue
		}
		out = append(out, evs...)
	}
	return out
}

func (d *Digest) reflect(untilStop context.Context, notes string, board []store.Item, sums []prompt.Summarized) ([]prompt.Op, error) {
	untilStop, cancel := context.WithTimeout(untilStop, stageTimeout)
	defer cancel()
	res, err := d.LLM.Run(untilStop, claude.Request{
		Model:   d.Config.ReflectorModel,
		System:  prompt.ReflectorSystem,
		Prompt:  prompt.Reflector(d.purpose(), notes, board, d.materials().run(untilStop), sums),
		Schema:  prompt.ReflectorSchema(),
		NoTools: true,
		Dir:     d.Config.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reflector: %w", err)
	}
	var out prompt.ReflectorOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reflector: decode: %w", err)
	}
	for _, o := range out.Ops {
		d.Log.Info("reflect", "op", o.Op, "item", o.ItemID, "kind", o.Kind, "title", o.Title, "reason", o.Reason)
	}
	if len(out.Ops) == 0 {
		d.Log.Info("reflect", "op", "none", "events", len(sums))
	}
	return out.Ops, nil
}

func (d *Digest) handleFailure(untilStop, ctx context.Context, err error, batch []store.Event, reflector bool, try func() error) error {
	if perr := try(); perr != nil {
		if untilStop.Err() == nil {
			d.recordOutage(ctx, perr, reflector)
		}
		return fmt.Errorf("%w（試しの発言も失敗: %w）", err, perr)
	}
	err = errors.Join(errEvents, err)
	if len(batch) > 1 {
		d.narrowed = len(batch) / 2
		return err
	}
	ev := batch[0]
	if ev.Attempts == 0 {
		d.freshFails++
	}
	if ev.OthersPassed && ev.Blamed+1 >= maxBlamed {
		msg := fmt.Sprintf("%d 回続けて消化に失敗した発言を飛ばしました。対応は要りません。\n%s", ev.Attempts+1, ev.Link)
		serr := d.Chat.Send(ctx, talk.OwnerDM, "", msg)
		if serr == nil {
			d.Log.Warn("skipped event", "link", ev.Link)
			return errors.Join(err, d.resolve(batch, func(s *store.State) {
				s.Skipped = append(s.Skipped, ev.ID)
				s.Skipped = s.Skipped[max(0, len(s.Skipped)-maxSkipped):]
			}))
		}
		err = errors.Join(err, fmt.Errorf("send skip notice: %w", serr))
	}
	return errors.Join(err, d.Store.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Inbox {
			if e := &s.Inbox[i]; e.ID == ev.ID {
				if e.RetryAt = d.Now(); e.Attempts > 0 {
					e.RetryAt = e.RetryAt.Add(d.Config.MaxWait << min(e.Attempts-1, maxBackoff))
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

func (d *Digest) resolve(batch []store.Event, then func(*store.State)) error {
	return d.Store.Update(func(s *store.State) bool {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool {
			return slices.ContainsFunc(batch, func(b store.Event) bool { return b.ID == e.ID })
		})
		then(s)
		s.Prune(d.Now(), keepClosed)
		return true
	})
}

func (d *Digest) purpose() string {
	if strings.TrimSpace(d.Config.Purpose) != "" {
		return d.Config.Purpose
	}
	return prompt.DefaultPurpose
}

func (d *Digest) keepsFailing() bool { return d.freshFails >= maxFreshFails }

func (d *Digest) limit() int { return cmp.Or(d.narrowed, maxBatch) }

func (d *Digest) onPass() { d.narrowed, d.freshFails = min(d.limit()*2, maxBatch), 0 }
