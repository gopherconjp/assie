package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

type Action string

const (
	ActionApprove Action = "approve"
	ActionReject  Action = "reject"
	ActionAck     Action = "ack"
	ActionDismiss Action = "dismiss"
)

const recentClosed = 3 * 24 * time.Hour

func (a *Assistant) expireOpen() {
	now := a.now()
	var expired []store.Item
	err := a.st.Update(func(s *store.State) bool {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusOpen && now.Sub(it.CreatedAt) >= a.cfg.Board.ExpireAfter {
				it.Status, it.Result, it.UpdatedAt = store.StatusRejected, "反応なし", now
				expired = append(expired, *it)
			}
		}
		return len(expired) > 0
	})
	if err != nil {
		a.log.Error("expire items", "err", err)
	}
	for _, it := range expired {
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ 反応なし", it.Kind, it.Title)); err != nil {
			a.log.Error("note", "err", err)
		}
	}
}

func (a *Assistant) recoverRunning() error {
	return a.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = a.now()
				changed = true
			}
		}
		return changed
	})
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

func (a *Assistant) apply(ctx context.Context, ops []prompt.Op) {
	for _, o := range ops {
		o.Title = chars.Fit(o.Title, store.MaxTitle)
		o.Detail = chars.Fit(o.Detail, store.MaxDetail)
		switch o.Op {
		case prompt.OpAdd:
			a.addItem(o)
		case prompt.OpUpdate:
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
		case prompt.OpClose:
			a.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Status != store.StatusOpen {
					return false
				}
				it.Status = store.StatusDone
				it.Result = "自動で閉じた: " + o.Reason
				return true
			})
		default:
			a.log.Warn("unknown op", "op", o.Op, "item", o.ItemID)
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

func (a *Assistant) addItem(o prompt.Op) {
	kind := o.Kind
	if !slices.Contains(store.Kinds, kind) {
		kind = store.KindInfo
	}
	o.Action = chars.Fit(chars.Reveal(actionOf(kind, o.Action, o.Title), chars.HiddenInProse), store.MaxAction)
	err := a.st.Update(func(s *store.State) bool {
		s.AddItem(store.Item{Kind: kind, Title: o.Title, Detail: o.Detail, Action: o.Action, Links: mergeLinks(nil, o.Links)}, a.now())
		return true
	})
	if err != nil {
		a.log.Error("add item", "err", err)
	}
}

func (a *Assistant) syncItems(ctx context.Context) {
	a.cards.syncing.Lock()
	defer a.cards.syncing.Unlock()
	var todo []store.Item
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if (it.MessageID == "" && !it.Closed()) || (it.MessageID != "" && !it.SyncedAt.Equal(it.UpdatedAt)) || it.OldMessageID != "" {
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

func (a *Assistant) syncItem(ctx context.Context, it store.Item) (store.Item, error) {
	var err error
	if it.OldMessageID != "" {
		if it, err = a.saveMessage(it.ID, func(*store.Item) {}); err != nil {
			return it, err
		}
	}
	msgID := it.MessageID
	if msgID == "" {
		msgID, err = a.chat.PostItem(ctx, it)
	} else if !it.SyncedAt.Equal(it.UpdatedAt) {
		err = a.chat.UpdateItem(ctx, it)
	}
	if err != nil {
		return it, err
	}
	it, err = a.saveMessage(it.ID, func(p *store.Item) { p.MessageID, p.SyncedAt = msgID, it.UpdatedAt })
	if err != nil || it.OldMessageID == "" {
		return it, err
	}
	if err := a.chat.DeleteMessage(ctx, talk.OwnerDM, it.OldMessageID); err != nil {
		a.log.Error("delete old item message", "id", it.ID, "err", err)
		return it, nil
	}
	return a.saveMessage(it.ID, func(p *store.Item) { p.OldMessageID = "" })
}

func (a *Assistant) saveMessage(id int, fn func(*store.Item)) (store.Item, error) {
	it, _, err := a.editItem(id, func(p *store.Item) bool { fn(p); return true })
	if err != nil {
		return it, fmt.Errorf("save message id: %w", err)
	}
	return it, nil
}

func (a *Assistant) item(id int) store.Item {
	var it store.Item
	a.st.View(func(s store.State) {
		if p := s.Item(id); p != nil {
			it = *p
		}
	})
	return it
}

func (a *Assistant) changeItem(ctx context.Context, id int, fn func(*store.Item) bool) (store.Item, bool) {
	it, changed, err := a.updateItem(id, fn)
	if err != nil {
		a.log.Error("update item", "id", id, "err", err)
	}
	if changed {
		a.syncItems(ctx)
	}
	return it, changed
}

func (a *Assistant) updateItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	return a.editItem(id, func(p *store.Item) bool {
		if !fn(p) {
			return false
		}
		p.UpdatedAt = a.now()
		return true
	})
}

func (a *Assistant) editItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	var it store.Item
	changed := false
	err := a.st.Update(func(s *store.State) bool {
		p := s.Item(id)
		if p == nil || !fn(p) {
			return false
		}
		it, changed = *p, true
		return true
	})
	return it, changed, err
}

func (a *Assistant) Decide(untilStop context.Context, id int, act Action, reason string) error {
	if untilStop.Err() != nil {
		return errors.New("shutting down")
	}
	it, ok := a.changeItem(context.WithoutCancel(untilStop), id, func(it *store.Item) bool {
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
	if it.Status == store.StatusRunning && !a.submit(untilStop, lane{item: it.ID}, func(ctx context.Context) { a.execute(ctx, it) }) {
		return errors.New("shutting down")
	}
	return nil
}

func (a *Assistant) execute(ctx context.Context, it store.Item) {
	t := a.turns.beginItem(it)
	res, err := a.runTurn(ctx, t, nil, prompt.Execute(it), "")
	a.turns.end(t)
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
	if err := a.chat.Send(ctx, talk.OwnerDM, it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}

func boardSummary(items []store.Item) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "- #%d [%s] %s", it.ID, it.Status.Label(), it.Title)
		if it.Status == store.StatusFailed && it.Result != "" {
			fmt.Fprintf(&b, "（%s）", chars.OneLine(it.Result))
		}
		b.WriteString("\n")
	}
	return b.String()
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
