package claude

import (
	"slices"
	"sync"
	"time"
	"uuid"
)

type Live struct {
	OnTaken  func(id string)
	OnResult func(res Result, err error, more bool)
	Timeout  time.Duration

	mu      sync.Mutex
	changed *sync.Cond
	queue   []Handover
	waiting map[string]string
	pushed  []string
	closed  bool
}

type Handover struct {
	Key  string
	Text string
}

func NewLive(timeout time.Duration) *Live {
	l := &Live{
		OnTaken:  func(string) {},
		OnResult: func(Result, error, bool) {},
		Timeout:  timeout,
		waiting:  map[string]string{},
	}
	l.changed = sync.NewCond(&l.mu)
	return l
}

func (l *Live) Push(id, text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	key := uuid.New().String()
	l.waiting[key] = id
	l.pushed = append(l.pushed, id)
	l.queue = append(l.queue, Handover{key, text})
	l.changed.Broadcast()
	return true
}

func (l *Live) Pushed(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.pushed, id)
}

func (l *Live) Next() (h Handover, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.queue) == 0 && !l.closed {
		l.changed.Wait()
	}
	if len(l.queue) == 0 {
		return Handover{}, false
	}
	h, l.queue = l.queue[0], l.queue[1:]
	return h, true
}

func (l *Live) Take(key string) (id string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id, ok = l.waiting[key]
	delete(l.waiting, key)
	return id, ok
}

func (l *Live) CloseIfAllTaken() (more bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.waiting) > 0 {
		return true
	}
	l.closed = true
	l.changed.Broadcast()
	return false
}

func (l *Live) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	l.changed.Broadcast()
}
