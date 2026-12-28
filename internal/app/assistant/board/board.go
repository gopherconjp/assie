package board

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

type Chat interface {
	PostItem(ctx context.Context, it store.Item) (string, error)
	UpdateItem(ctx context.Context, it store.Item) error
	PostPlaceholder(ctx context.Context, it store.Item) (string, error)
	DeleteMessage(ctx context.Context, to talk.Place, messageID string) error
}

type Board struct {
	ExpireAfter time.Duration
	Store       *store.Store
	Chat        Chat
	Log         *slog.Logger
	Now         func() time.Time
	Notes       *sharedfile.Notes
	Syncing     sync.Mutex

	resending sync.Mutex
}

type Action string

const (
	Approve Action = "approve"
	Reject  Action = "reject"
	Ack     Action = "ack"
	Dismiss Action = "dismiss"
)

const recentClosed = 3 * 24 * time.Hour

func (b *Board) Expire() {
	now := b.Now()
	var expired []store.Item
	err := b.Store.Update(func(s *store.State) bool {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusOpen && now.Sub(it.CreatedAt) >= b.ExpireAfter {
				it.Status, it.Result, it.UpdatedAt = store.StatusRejected, "反応なし", now
				expired = append(expired, *it)
			}
		}
		return len(expired) > 0
	})
	if err != nil {
		b.Log.Error("expire items", "err", err)
	}
	for _, it := range expired {
		b.recordVerdict(it, it.Result)
	}
}

func (b *Board) recordVerdict(it store.Item, verdict string) {
	if err := b.Notes.Append(fmt.Sprintf("%s「%s」→ %s", it.Kind, it.Title, verdict), b.Now()); err != nil {
		b.Log.Error("note", "err", err)
	}
}

func (b *Board) RecoverRunning() error {
	return b.Store.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = b.Now()
				changed = true
			}
		}
		return changed
	})
}

func ItemsIn(s store.State, now time.Time, withClosed bool) []store.Item {
	var out []store.Item
	for _, it := range s.Items {
		if !it.Closed() || (withClosed && now.Sub(it.UpdatedAt) <= recentClosed) {
			out = append(out, it)
		}
	}
	return out
}

func (b *Board) Apply(ctx context.Context, ops []prompt.Op) {
	for _, o := range ops {
		o.Title = chars.Fit(o.Title, store.MaxTitle)
		o.Detail = chars.Fit(o.Detail, store.MaxDetail)
		switch o.Op {
		case prompt.OpAdd:
			b.addItem(o)
		case prompt.OpUpdate:
			b.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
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
		case prompt.OpClose:
			b.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Status != store.StatusOpen {
					return false
				}
				it.Status = store.StatusDone
				it.Result = "自動で閉じた: " + o.Reason
				return true
			})
		default:
			b.Log.Warn("unknown op", "op", o.Op, "item", o.ItemID)
		}
	}
	b.Sync(ctx)
}

func actionOf(kind store.Kind, action, title string) string {
	action = strings.TrimSpace(action)
	if action == "" && kind == store.KindTask {
		return title
	}
	return action
}

func (b *Board) addItem(o prompt.Op) {
	kind := o.Kind
	if !slices.Contains(store.Kinds, kind) {
		kind = store.KindInfo
	}
	o.Action = chars.Fit(chars.Reveal(actionOf(kind, o.Action, o.Title), chars.HiddenInProse), store.MaxAction)
	err := b.Store.Update(func(s *store.State) bool {
		s.AddItem(store.Item{Kind: kind, Title: o.Title, Detail: o.Detail, Action: o.Action, Links: mergeLinks(nil, o.Links)}, b.Now())
		return true
	})
	if err != nil {
		b.Log.Error("add item", "err", err)
	}
}

func (b *Board) item(id int) store.Item {
	var it store.Item
	b.Store.View(func(s store.State) {
		if p := s.Item(id); p != nil {
			it = *p
		}
	})
	return it
}

func (b *Board) changeItem(ctx context.Context, id int, fn func(*store.Item) bool) (store.Item, bool) {
	it, changed, err := b.updateItem(id, fn)
	if err != nil {
		b.Log.Error("update item", "id", id, "err", err)
	}
	if changed {
		b.Sync(ctx)
	}
	return it, changed
}

func (b *Board) updateItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	return b.editItem(id, func(p *store.Item) bool {
		if !fn(p) {
			return false
		}
		p.UpdatedAt = b.Now()
		return true
	})
}

func (b *Board) editItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	var it store.Item
	changed := false
	err := b.Store.Update(func(s *store.State) bool {
		p := s.Item(id)
		if p == nil || !fn(p) {
			return false
		}
		it, changed = *p, true
		return true
	})
	return it, changed, err
}

func (b *Board) Decide(ctx context.Context, id int, act Action, reason string) (store.Item, error) {
	it, ok := b.changeItem(ctx, id, func(it *store.Item) bool {
		if !it.Actionable() {
			return false
		}
		switch act {
		case Approve:
			it.Action = actionOf(it.Kind, it.Action, it.Title)
			if it.Kind == store.KindTask || it.Action != "" {
				it.Status = store.StatusRunning
			} else {
				it.Status = store.StatusDone
				it.Result = "承認"
			}
		case Reject:
			it.Status = store.StatusRejected
			it.Result = "しない"
			if reason != "" {
				it.Result += ": " + reason
			}
		case Ack:
			it.Status = store.StatusDone
			it.Result = "既読"
		case Dismiss:
			it.Status = store.StatusRejected
			it.Result = "不要"
		default:
			return false
		}
		return true
	})
	if !ok {
		return it, fmt.Errorf("item %d is not open", id)
	}
	if act != Ack {
		verdict := it.Result
		if act == Approve {
			verdict = "する"
		}
		b.recordVerdict(it, verdict)
	}
	return it, nil
}

func (b *Board) Finish(ctx context.Context, id int, status store.Status, result string) store.Item {
	it, _ := b.changeItem(ctx, id, func(p *store.Item) bool {
		p.Status, p.Result = status, result
		return true
	})
	return it
}

func (b *Board) OpenItems() []store.Item {
	var open []store.Item
	b.Store.View(func(s store.State) { open = ItemsIn(s, b.Now(), false) })
	return open
}

func (b *Board) Close(id int, reason string) (store.Item, bool, error) {
	return b.updateItem(id, func(it *store.Item) bool {
		if !it.Actionable() {
			return false
		}
		it.Status = store.StatusDone
		it.Result = "会話で済ませた: " + chars.OneLine(reason)
		return true
	})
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
