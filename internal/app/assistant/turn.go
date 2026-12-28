package assistant

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

type kind int

const (
	notTalking kind = iota
	inDM
	inChannel
)

func kindOf(where talk.Place) kind {
	switch where {
	case talk.OwnerDM:
		return inDM
	case talk.Place{}:
		return notTalking
	}
	return inChannel
}

type turn struct {
	key     string
	lane    workload.Lane
	name    string
	request Msg
	midway  *exchange
	mu      sync.Mutex
	kind    kind
	routine string
	done    []int
	asks    int
	closed  []store.Item
}

func (t *turn) now() (kind, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.kind, t.routine
}

func (t *turn) member() string {
	return t.request.Place.Member()
}

func (t *turn) withOwner() (routine string, ok bool) {
	talking, routine := t.now()
	return routine, talking == inDM || routine != ""
}

func (t *turn) asksIn() (where talk.Place, routine string, ok bool) {
	talking, routine := t.now()
	switch {
	case talking == inDM || routine != "":
		return talk.OwnerDM, routine, true
	case talking == inChannel && t.request.ID != "":
		return t.request.Place, "", true
	}
	return talk.Place{}, "", false
}

func (t *turn) readByOthers() bool {
	talking, _ := t.now()
	return talking == inChannel
}

func (t *turn) mayReachOthers(asked string) bool {
	return t.key != asked || t.readByOthers()
}

func (t *turn) mayAsk() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.asks++
	return !t.request.Place.Guest() || t.asks <= maxGuestQuestions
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
	t.kind, t.routine, t.closed = notTalking, "", nil
	return closed
}

func (t *turn) closeInDM(closeItem func() (store.Item, bool, error)) (isDM, closed bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.kind != inDM {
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

func (ts *turns) begin(p kind, routine string) *turn {
	return ts.start(&turn{lane: workload.Lane{Routine: routine}, kind: p, routine: routine, name: "ルーティン「" + routine + "」"})
}

func (ts *turns) talk(where talk.Place) *turn {
	return ts.hear(Msg{Place: where})
}

func (ts *turns) hear(m Msg) *turn {
	return ts.start(&turn{lane: workload.Lane{Place: m.Place}, name: nameOf(m.Place), kind: kindOf(m.Place), request: m})
}

func nameOf(where talk.Place) string {
	switch {
	case where == talk.OwnerDM:
		return "DM の会話"
	case where.Member() != "":
		return where.Who() + " が <#" + where.Channel() + "> で頼んだ作業（オーナーの依頼ではない）"
	}
	return "チャンネルの会話（<#" + where.Channel() + ">）"
}

func (ts *turns) beginItem(it store.Item) *turn {
	return ts.start(&turn{lane: workload.Lane{Item: it.ID}, name: fmt.Sprintf("承認した項目の実行（#%d `%s`）", it.ID, strings.ReplaceAll(chars.OneLine(it.Title), "`", "'"))})
}

func (ts *turns) beginHandoff(where talk.Place) *turn {
	if where == talk.OwnerDM {
		return ts.start(&turn{lane: workload.Lane{Place: where}, name: "DM の会話の引き継ぎ"})
	}
	return ts.talk(where)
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

func (ts *turns) find(key string) (*turn, bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	t, ok := ts.running[key]
	return t, ok
}

func (ts *turns) members() []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	var ids []string
	for _, t := range ts.running {
		if id := t.member(); id != "" && !t.request.Place.Guest() && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (ts *turns) of(key string) *turn {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if t, ok := ts.running[key]; ok {
		return t
	}
	for _, t := range ts.running {
		if t.readByOthers() && !t.request.Place.Guest() {
			return &turn{kind: inChannel}
		}
	}
	return &turn{}
}
