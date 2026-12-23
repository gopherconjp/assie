package agent

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

const TurnEnv = "ASSIE_TURN"

type place int

const (
	notTalking place = iota
	inDM
	inChannel
)

type turn struct {
	key     string
	mu      sync.Mutex
	place   place
	routine string
	done    []int
	closed  []store.Item
	live    *claude.Live
	extend  func()
}

func (t *turn) now() (place, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.place, t.routine
}

func (t *turn) limit(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if t.live == nil {
		return context.WithTimeout(ctx, d)
	}
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(d, cancel)
	t.extend = func() { timer.Reset(d) }
	return ctx, func() {
		timer.Stop()
		cancel()
	}
}

func (t *turn) name() string {
	place, routine := t.now()
	switch {
	case routine != "":
		return "ルーティン「" + routine + "」"
	case place == inDM:
		return "DM の会話"
	case place == inChannel:
		return "チャンネルの会話"
	}
	return "承認した項目の実行か、会話の引き継ぎ"
}

func (t *turn) withOwner() (routine string, ok bool) {
	place, routine := t.now()
	return routine, place == inDM || routine != ""
}

func (t *turn) readByOthers() bool {
	place, _ := t.now()
	return place == inChannel
}

func (t *turn) learnDone(questions []int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.done = append(t.done, questions...)
}

func (t *turn) knowsDone(question int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Contains(t.done, question)
}

func (t *turn) end() []store.Item {
	t.mu.Lock()
	defer t.mu.Unlock()
	closed := t.closed
	t.place, t.routine, t.closed = notTalking, "", nil
	return closed
}

func (t *turn) closeInDM(closeItem func() (store.Item, bool, error)) (isDM, closed bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.place != inDM {
		return false, false, nil
	}
	it, closed, err := closeItem()
	if closed {
		t.closed = append(t.closed, it)
	}
	return true, closed, err
}

type turns struct {
	mu      sync.Mutex
	running map[string]*turn
}

func (ts *turns) begin(p place, routine string) *turn {
	t := &turn{key: rand.Text(), place: p, routine: routine}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.running == nil {
		ts.running = map[string]*turn{}
	}
	ts.running[t.key] = t
	return t
}

func (ts *turns) end(t *turn) []store.Item {
	ts.mu.Lock()
	delete(ts.running, t.key)
	ts.mu.Unlock()
	return t.end()
}

func (ts *turns) of(key string) *turn {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if t, ok := ts.running[key]; ok {
		return t
	}
	for _, t := range ts.running {
		if t.readByOthers() {
			return &turn{place: inChannel}
		}
	}
	return &turn{}
}
