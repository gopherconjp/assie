package assistant

import (
	"crypto/rand"
	"slices"
	"sync"

	"github.com/gopherconjp/assie/internal/app/assistant/dest"
	"github.com/gopherconjp/assie/internal/app/store"
)

const TurnEnv = "ASSIE_TURN"

type place int

const (
	notTalking place = iota
	inDM
	inChannel
)

func placeOf(where dest.Dest) place {
	switch where {
	case dest.OwnerDM:
		return inDM
	case dest.Dest{}:
		return notTalking
	}
	return inChannel
}

type turn struct {
	key     string
	request Msg
	midway  *exchange
	mu      sync.Mutex
	place   place
	routine string
	done    []int
	asks    int
	closed  []store.Item
}

func (t *turn) now() (place, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.place, t.routine
}

func (t *turn) member() string {
	return t.request.Dest.Member()
}

func (t *turn) name() string {
	place, routine := t.now()
	switch {
	case routine != "":
		return "ルーティン「" + routine + "」"
	case t.member() != "":
		return t.request.Dest.Who() + " がチャンネルで頼んだ作業（オーナーの依頼ではない）"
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

func (t *turn) asksIn() (where dest.Dest, routine string, ok bool) {
	place, routine := t.now()
	switch {
	case place == inDM || routine != "":
		return dest.OwnerDM, routine, true
	case place == inChannel && t.request.ID != "":
		return t.request.Dest, "", true
	}
	return dest.Dest{}, "", false
}

func (t *turn) readByOthers() bool {
	place, _ := t.now()
	return place == inChannel
}

func (t *turn) mayAsk() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.asks++
	return !t.request.Dest.Guest() || t.asks <= maxGuestQuestions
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
	return ts.start(&turn{place: p, routine: routine})
}

func (ts *turns) talk(where dest.Dest) *turn {
	return ts.hear(Msg{Dest: where})
}

func (ts *turns) hear(m Msg) *turn {
	return ts.start(&turn{place: placeOf(m.Dest), request: m})
}

func (ts *turns) start(t *turn) *turn {
	t.key = rand.Text()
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
		if t.readByOthers() && !t.request.Dest.Guest() {
			return &turn{place: inChannel, request: Msg{Dest: t.request.Dest}}
		}
	}
	return &turn{}
}
