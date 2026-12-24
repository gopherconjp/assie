package agent

import (
	"context"
	"slices"
	"sync"

	"github.com/gopherconjp/assie/internal/claude"
)

type msgQueue struct {
	mu      sync.Mutex
	waiting map[Dest]*batch
	talking *joinable
	cli     string
}

type batch struct {
	msgs []Msg
}

type joinable struct {
	live   *claude.Live
	left   *batch
	handed []string
}

func (q *msgQueue) add(untilStop context.Context, m Msg) (take func(*claude.Live) []Msg, first bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.waiting[m.Dest]
	joins := b == nil && q.talking != nil && m.Dest == OwnerDM && !m.answered.Answered() && untilStop.Err() == nil
	switch {
	case joins && q.talking.live.Push(m.ID, midwayPrompt(q.cli, m)):
		b = q.talking.left
		q.talking.handed = append(q.talking.handed, m.ID)
	case b == nil:
		b = &batch{}
		if q.waiting == nil {
			q.waiting = map[Dest]*batch{}
		}
		q.waiting[m.Dest] = b
	}
	b.msgs = append(b.msgs, m)
	return func(live *claude.Live) []Msg { return q.take(m.Dest, b, live) }, len(b.msgs) == 1
}

func (q *msgQueue) take(where Dest, b *batch, live *claude.Live) []Msg {
	q.mu.Lock()
	defer q.mu.Unlock()
	msgs := b.msgs
	b.msgs = nil
	if q.waiting[where] == b {
		delete(q.waiting, where)
	}
	if live != nil && len(msgs) > 0 {
		q.talking = &joinable{live: live, left: &batch{}}
	}
	return msgs
}

func (q *msgQueue) joined(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.talking != nil {
		q.talking.left.msgs = slices.DeleteFunc(q.talking.left.msgs, func(m Msg) bool { return m.ID == id })
	}
}

func (q *msgQueue) handedOver(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.talking != nil && slices.Contains(q.talking.handed, id)
}

func (q *msgQueue) stopJoining() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.talking != nil {
		q.talking.live.Close()
	}
}

func (q *msgQueue) endTalk() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.talking != nil {
		q.talking.live.Close()
		q.talking = nil
	}
}
