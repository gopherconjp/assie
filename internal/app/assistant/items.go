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
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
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

func (c *cards) expireOpen() {
	now := c.now()
	var expired []store.Item
	err := c.st.Update(func(s *store.State) bool {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusOpen && now.Sub(it.CreatedAt) >= c.board.ExpireAfter {
				it.Status, it.Result, it.UpdatedAt = store.StatusRejected, "反応なし", now
				expired = append(expired, *it)
			}
		}
		return len(expired) > 0
	})
	if err != nil {
		c.log.Error("expire items", "err", err)
	}
	for _, it := range expired {
		c.recordVerdict(it, it.Result)
	}
}

func (c *cards) recordVerdict(it store.Item, verdict string) {
	if err := c.notes.Append(fmt.Sprintf("%s「%s」→ %s", it.Kind, it.Title, verdict), c.now()); err != nil {
		c.log.Error("note", "err", err)
	}
}

func (c *cards) recoverRunning() error {
	return c.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = c.now()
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

func (c *cards) apply(ctx context.Context, ops []prompt.Op) {
	for _, o := range ops {
		o.Title = chars.Fit(o.Title, store.MaxTitle)
		o.Detail = chars.Fit(o.Detail, store.MaxDetail)
		switch o.Op {
		case prompt.OpAdd:
			c.addItem(o)
		case prompt.OpUpdate:
			c.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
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
			c.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Status != store.StatusOpen {
					return false
				}
				it.Status = store.StatusDone
				it.Result = "自動で閉じた: " + o.Reason
				return true
			})
		default:
			c.log.Warn("unknown op", "op", o.Op, "item", o.ItemID)
		}
	}
	c.syncItems(ctx)
}

func actionOf(kind store.Kind, action, title string) string {
	action = strings.TrimSpace(action)
	if action == "" && kind == store.KindTask {
		return title
	}
	return action
}

func (c *cards) addItem(o prompt.Op) {
	kind := o.Kind
	if !slices.Contains(store.Kinds, kind) {
		kind = store.KindInfo
	}
	o.Action = chars.Fit(chars.Reveal(actionOf(kind, o.Action, o.Title), chars.HiddenInProse), store.MaxAction)
	err := c.st.Update(func(s *store.State) bool {
		s.AddItem(store.Item{Kind: kind, Title: o.Title, Detail: o.Detail, Action: o.Action, Links: mergeLinks(nil, o.Links)}, c.now())
		return true
	})
	if err != nil {
		c.log.Error("add item", "err", err)
	}
}

func (c *cards) syncItems(ctx context.Context) {
	c.syncing.Lock()
	defer c.syncing.Unlock()
	var todo []store.Item
	c.st.View(func(s store.State) {
		for _, it := range s.Items {
			if (it.MessageID == "" && !it.Closed()) || (it.MessageID != "" && !it.SyncedAt.Equal(it.UpdatedAt)) || it.OldMessageID != "" {
				todo = append(todo, it)
			}
		}
	})
	for _, it := range todo {
		if _, err := c.syncItem(ctx, it); err != nil {
			c.log.Error("sync item message", "id", it.ID, "err", err)
		}
	}
}

func (c *cards) syncItem(ctx context.Context, it store.Item) (store.Item, error) {
	var err error
	if it.OldMessageID != "" {
		if it, err = c.saveMessage(it.ID, func(*store.Item) {}); err != nil {
			return it, err
		}
	}
	msgID := it.MessageID
	if msgID == "" {
		msgID, err = c.chat.PostItem(ctx, it)
	} else if !it.SyncedAt.Equal(it.UpdatedAt) {
		err = c.chat.UpdateItem(ctx, it)
	}
	if err != nil {
		return it, err
	}
	it, err = c.saveMessage(it.ID, func(p *store.Item) { p.MessageID, p.SyncedAt = msgID, it.UpdatedAt })
	if err != nil || it.OldMessageID == "" {
		return it, err
	}
	if err := c.chat.DeleteMessage(ctx, talk.OwnerDM, it.OldMessageID); err != nil {
		c.log.Error("delete old item message", "id", it.ID, "err", err)
		return it, nil
	}
	return c.saveMessage(it.ID, func(p *store.Item) { p.OldMessageID = "" })
}

func (c *cards) saveMessage(id int, fn func(*store.Item)) (store.Item, error) {
	it, _, err := c.editItem(id, func(p *store.Item) bool { fn(p); return true })
	if err != nil {
		return it, fmt.Errorf("save message id: %w", err)
	}
	return it, nil
}

func (c *cards) item(id int) store.Item {
	var it store.Item
	c.st.View(func(s store.State) {
		if p := s.Item(id); p != nil {
			it = *p
		}
	})
	return it
}

func (c *cards) changeItem(ctx context.Context, id int, fn func(*store.Item) bool) (store.Item, bool) {
	it, changed, err := c.updateItem(id, fn)
	if err != nil {
		c.log.Error("update item", "id", id, "err", err)
	}
	if changed {
		c.syncItems(ctx)
	}
	return it, changed
}

func (c *cards) updateItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	return c.editItem(id, func(p *store.Item) bool {
		if !fn(p) {
			return false
		}
		p.UpdatedAt = c.now()
		return true
	})
}

func (c *cards) editItem(id int, fn func(*store.Item) bool) (store.Item, bool, error) {
	var it store.Item
	changed := false
	err := c.st.Update(func(s *store.State) bool {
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
	it, err := a.cards.decide(context.WithoutCancel(untilStop), id, act, reason)
	if err != nil {
		return err
	}
	if it.Status == store.StatusRunning && !a.work.Submit(untilStop, workload.Lane{Item: it.ID}, func(ctx context.Context) { a.execute(ctx, it) }) {
		return errors.New("shutting down")
	}
	return nil
}

func (c *cards) decide(ctx context.Context, id int, act Action, reason string) (store.Item, error) {
	it, ok := c.changeItem(ctx, id, func(it *store.Item) bool {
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
		return it, fmt.Errorf("item %d is not open", id)
	}
	if act != ActionAck {
		verdict := it.Result
		if act == ActionApprove {
			verdict = "する"
		}
		c.recordVerdict(it, verdict)
	}
	return it, nil
}

func (a *Assistant) execute(ctx context.Context, it store.Item) {
	t := a.talks.turns.beginItem(it)
	res, err := a.agent.runTurn(ctx, t, nil, prompt.Execute(it), "")
	a.talks.turns.end(t)
	status, text := store.StatusDone, strings.TrimSpace(res.Text)
	if err != nil {
		status, text = store.StatusFailed, "実行に失敗しました: "+err.Error()
	} else if reason, notDone := strings.CutPrefix(text, prompt.NotDone); notDone {
		status, text = store.StatusFailed, "実行できませんでした: "+strings.TrimSpace(reason)
	}
	it = a.cards.finish(ctx, it.ID, status, text)
	prefix := "反映しました: "
	if status == store.StatusFailed {
		prefix = ""
	}
	if err := a.chat.Send(ctx, talk.OwnerDM, it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}

func (c *cards) finish(ctx context.Context, id int, status store.Status, result string) store.Item {
	it, _ := c.changeItem(ctx, id, func(p *store.Item) bool {
		p.Status, p.Result = status, result
		return true
	})
	return it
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
