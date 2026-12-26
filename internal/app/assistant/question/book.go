package question

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Chat interface {
	PostQuestion(ctx context.Context, q store.Question) (string, error)
	UpdateQuestion(ctx context.Context, q store.Question) error
	DeleteMessage(ctx context.Context, to talk.Place, messageID string) error
}

type Book struct {
	Store   *store.Store
	Chat    Chat
	Log     *slog.Logger
	Now     func() time.Time
	Board   *config.Board
	Syncing *sync.Mutex
}

func (b *Book) Post(ctx context.Context, q store.Question, replace []int, knowsDone func(int) bool) (id int, replaced []int, err error) {
	where := PlaceOf(q)
	q.AskedAt = b.Now()
	q.ID = int(q.AskedAt.UnixNano())
	asked := false
	gone := ""
	if err = b.Store.Update(func(s *store.State) bool {
		var open []int
		for _, p := range s.Questions {
			if !p.Closed() && PlaceOf(p) == where {
				open = append(open, p.ID)
			}
		}
		gone = NotWaiting(replace, open)
		asked = slices.ContainsFunc(s.Questions, func(p store.Question) bool {
			return p.Text == q.Text && p.Then == q.Then && slices.EqualFunc(p.Options, q.Options, sameLabel) && !knowsDone(p.ID) && b.shownBy(q.Routine, p) && !slices.Contains(replace, p.ID)
		})
		if asked || gone != "" {
			return false
		}
		for slices.ContainsFunc(s.Questions, func(p store.Question) bool { return p.ID == q.ID }) {
			q.ID++
		}
		s.Questions = append(s.Questions, q)
		return true
	}); err != nil {
		return 0, nil, fmt.Errorf("質問を出しませんでした: %w", err)
	}
	if gone != "" {
		return 0, nil, errors.New("質問を出しませんでした: " + gone)
	}
	if asked {
		return 0, nil, errors.New("質問を出しませんでした: 同じ質問が、もうオーナーの答えを待っているか、このルーティンが動いている間に済みました")
	}
	messageID, err := b.Chat.PostQuestion(ctx, q)
	if err != nil {
		return 0, nil, fmt.Errorf("質問を出せませんでした: %w", err)
	}
	b.update(func(p *store.Question) bool {
		if p.ID == q.ID {
			p.MessageID = messageID
			return true
		}
		if !b.withdrawIfAsked(where, p, replace) {
			return false
		}
		replaced = append(replaced, p.ID)
		return true
	})
	return q.ID, replaced, nil
}

func (b *Book) withdrawIfAsked(where talk.Place, q *store.Question, ids []int) bool {
	if q.Closed() || PlaceOf(*q) != where || !slices.Contains(ids, q.ID) {
		return false
	}
	q.WithdrawnAt = b.Now()
	return true
}

func NotWaiting(asked, settled []int) string {
	left := slices.DeleteFunc(slices.Clone(asked), func(id int) bool { return slices.Contains(settled, id) })
	if len(left) == 0 {
		return ""
	}
	return prompt.Numbers(left) + " は、答えを待っている質問ではありません（先に答えが届いたか、もう終わっています。届いた答えは、次の依頼として会話に渡ります）"
}

func sameLabel(a, b store.Option) bool {
	return a.Label == b.Label
}

func (b *Book) Withdraw(where talk.Place, ids []int) (withdrawn []store.Question, err error) {
	err = b.change(func(q *store.Question) bool {
		if !b.withdrawIfAsked(where, q, ids) {
			return false
		}
		withdrawn = append(withdrawn, *q)
		return true
	})
	return withdrawn, err
}

func (b *Book) selected(match func(store.Question) bool) []store.Question {
	var out []store.Question
	b.Store.View(func(s store.State) {
		for _, q := range s.Questions {
			if match(q) {
				out = append(out, q)
			}
		}
	})
	return out
}

func (b *Book) Waiting(where talk.Place) []store.Question {
	return b.selected(func(q store.Question) bool {
		return PlaceOf(q) == where && !q.Closed() && q.MessageID != "" && !b.overdue(q)
	})
}

func (b *Book) Undelivered() []store.Question {
	return b.selected(func(q store.Question) bool { return q.Answered() && !q.Delivered })
}

func (b *Book) shownBy(routine string, q store.Question) bool {
	return routine != "" && q.Routine == routine && q.MessageID != "" && !b.overdue(q)
}

func (b *Book) Done() []int {
	var ids []int
	for _, q := range b.selected(store.Question.Done) {
		ids = append(ids, q.ID)
	}
	return ids
}

func (b *Book) AskedBy(routine string) []store.Question {
	return b.selected(func(q store.Question) bool { return b.shownBy(routine, q) })
}

func (b *Book) Settle(messageID string, match func(store.Question) bool, answer func(*store.Question)) (store.Question, bool) {
	var q store.Question
	b.update(func(p *store.Question) bool {
		if p.Closed() || !match(*p) {
			return false
		}
		p.MessageID = messageID
		if b.overdue(*p) {
			p.Expired = true
			return true
		}
		answer(p)
		p.AnsweredAt = b.Now()
		q = *p
		return true
	})
	return q, q.Answered()
}

func (b *Book) MarkDelivered(ids []int) {
	b.update(func(q *store.Question) bool {
		if !slices.Contains(ids, q.ID) {
			return false
		}
		q.Delivered = true
		return true
	})
}

func (b *Book) overdue(q store.Question) bool {
	return b.Now().Sub(q.UpdatedAt()) >= b.Board.ExpireAfter
}

func (b *Book) Expire() {
	b.update(func(q *store.Question) bool {
		if q.Closed() || !b.overdue(*q) {
			return false
		}
		q.Expired = true
		return true
	})
}

func (b *Book) update(fn func(*store.Question) bool) {
	if err := b.change(fn); err != nil {
		b.Log.Error("save questions", "err", err)
	}
}

func (b *Book) change(fn func(*store.Question) bool) error {
	return b.Store.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Questions {
			changed = fn(&s.Questions[i]) || changed
		}
		if !changed {
			return false
		}
		s.DropFinishedQuestions(b.Now().Add(-b.Board.ExpireAfter))
		return true
	})
}

func (b *Book) Sync(ctx context.Context) {
	b.Syncing.Lock()
	defer b.Syncing.Unlock()
	todo := b.selected(func(q store.Question) bool {
		return q.MessageID != "" && (q.Done() && !q.Deleted || q.Answered() && !q.Delivered && !q.Synced)
	})
	if len(todo) == 0 {
		return
	}
	if err := b.Store.Flush(); err != nil {
		b.Log.Error("save questions before closing messages", "err", err)
		return
	}
	for _, q := range todo {
		var err error
		if q.Done() {
			err = b.Chat.DeleteMessage(ctx, PlaceOf(q), q.MessageID)
		} else {
			err = b.Chat.UpdateQuestion(ctx, q)
		}
		if err != nil {
			b.Log.Error("sync question message", "id", q.ID, "err", err)
			continue
		}
		b.update(func(p *store.Question) bool {
			if p.ID != q.ID {
				return false
			}
			p.Synced, p.Deleted = true, q.Done()
			return true
		})
	}
}
