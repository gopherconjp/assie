package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

type questionChat interface {
	PostQuestion(ctx context.Context, q store.Question) (string, error)
	UpdateQuestion(ctx context.Context, q store.Question) error
	DeleteMessage(ctx context.Context, to Dest, messageID string) error
}

type questionBook struct {
	st      *store.Store
	chat    questionChat
	log     *slog.Logger
	now     func() time.Time
	board   *config.Board
	syncing sync.Locker
}

func (b *questionBook) post(ctx context.Context, q store.Question, replace []int, knowsDone func(int) bool) (id int, replaced []int, err error) {
	where := QuestionDest(q)
	q.AskedAt = b.now()
	q.ID = int(q.AskedAt.UnixNano())
	asked := false
	var gone []int
	if err := b.st.Update(func(s *store.State) bool {
		var open []int
		for _, p := range s.Questions {
			if !p.Closed() && QuestionDest(p) == where {
				open = append(open, p.ID)
			}
		}
		gone = without(replace, open)
		asked = slices.ContainsFunc(s.Questions, func(p store.Question) bool {
			return p.Text == q.Text && p.Then == q.Then && slices.EqualFunc(p.Options, q.Options, sameLabel) && !knowsDone(p.ID) && b.shownBy(q.Routine, p) && !slices.Contains(replace, p.ID)
		})
		if asked || len(gone) > 0 {
			return false
		}
		s.Questions = append(s.Questions, q)
		return true
	}); err != nil {
		return 0, nil, fmt.Errorf("質問を出しませんでした: %w", err)
	}
	if len(gone) > 0 {
		return 0, nil, fmt.Errorf("質問を出しませんでした: %s%s", numbers(gone), notWaiting)
	}
	if asked {
		return 0, nil, errors.New("質問を出しませんでした: 同じ質問が、もうオーナーの答えを待っているか、このルーティンが動いている間に済みました")
	}
	messageID, err := b.chat.PostQuestion(ctx, q)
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

func (b *questionBook) withdrawIfAsked(where Dest, q *store.Question, ids []int) bool {
	if q.Closed() || QuestionDest(*q) != where || !slices.Contains(ids, q.ID) {
		return false
	}
	q.WithdrawnAt = b.now()
	return true
}

func without(ids, drop []int) []int {
	return slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return slices.Contains(drop, id) })
}

func sameLabel(a, b store.Option) bool {
	return a.Label == b.Label
}

func (b *questionBook) withdraw(where Dest, ids []int) (withdrawn []store.Question, err error) {
	err = b.change(func(q *store.Question) bool {
		if !b.withdrawIfAsked(where, q, ids) {
			return false
		}
		withdrawn = append(withdrawn, *q)
		return true
	})
	return withdrawn, err
}

func (b *questionBook) waiting(where Dest) []store.Question {
	var out []store.Question
	b.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if QuestionDest(q) == where && !q.Closed() && q.MessageID != "" && !b.overdue(q) {
				out = append(out, q)
			}
		}
	})
	return out
}

func (b *questionBook) undelivered() []store.Question {
	var out []store.Question
	b.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Answered() && !q.Delivered {
				out = append(out, q)
			}
		}
	})
	return out
}

func (b *questionBook) shownBy(routine string, q store.Question) bool {
	return routine != "" && q.Routine == routine && q.MessageID != "" && !b.overdue(q)
}

func (b *questionBook) done() []int {
	var ids []int
	b.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Done() {
				ids = append(ids, q.ID)
			}
		}
	})
	return ids
}

func (b *questionBook) askedBy(routine string) []prompt.Asked {
	var out []prompt.Asked
	b.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if b.shownBy(routine, q) {
				v := viewAsked(q)
				v.Then, v.Withdrawn = q.Then, q.Withdrawn()
				if !q.Delivered {
					v.Answer, v.Description = "", ""
				}
				out = append(out, v)
			}
		}
	})
	return out
}

func (b *questionBook) settle(messageID string, match func(store.Question) bool, answer func(*store.Question)) (store.Question, bool) {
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
		p.AnsweredAt = b.now()
		q = *p
		return true
	})
	return q, q.Answered()
}

func (b *questionBook) markDelivered(ids []int) {
	b.update(func(q *store.Question) bool {
		if !slices.Contains(ids, q.ID) {
			return false
		}
		q.Delivered = true
		return true
	})
}

func (b *questionBook) overdue(q store.Question) bool {
	return b.now().Sub(q.UpdatedAt()) >= b.board.ExpireAfter
}

func (b *questionBook) expire() {
	b.update(func(q *store.Question) bool {
		if q.Closed() || !b.overdue(*q) {
			return false
		}
		q.Expired = true
		return true
	})
}

func (b *questionBook) update(fn func(*store.Question) bool) {
	if err := b.change(fn); err != nil {
		b.log.Error("save questions", "err", err)
	}
}

func (b *questionBook) change(fn func(*store.Question) bool) error {
	return b.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Questions {
			changed = fn(&s.Questions[i]) || changed
		}
		if !changed {
			return false
		}
		s.DropFinishedQuestions(b.now().Add(-b.board.ExpireAfter))
		return true
	})
}

func (b *questionBook) sync(ctx context.Context) {
	b.syncing.Lock()
	defer b.syncing.Unlock()
	var todo []store.Question
	b.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.MessageID != "" && (q.Done() && !q.Deleted || q.Answered() && !q.Delivered && !q.Synced) {
				todo = append(todo, q)
			}
		}
	})
	if len(todo) == 0 {
		return
	}
	if err := b.st.Flush(); err != nil {
		b.log.Error("save questions before closing messages", "err", err)
		return
	}
	for _, q := range todo {
		var err error
		if q.Done() {
			err = b.chat.DeleteMessage(ctx, QuestionDest(q), q.MessageID)
		} else {
			err = b.chat.UpdateQuestion(ctx, q)
		}
		if err != nil {
			b.log.Error("sync question message", "id", q.ID, "err", err)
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
