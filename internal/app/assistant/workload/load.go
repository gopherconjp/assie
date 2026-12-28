package workload

import "sync"

type load struct {
	mu     sync.Mutex
	busy   int
	closed bool
	idle   func() bool
}

func (l *load) Enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.busy++
	return true
}

func (l *load) Exit() {
	l.change(func() { l.busy-- })
}

func (l *load) RunWithin(fn func()) {
	if l.Enter() {
		defer l.Exit()
		fn()
	}
}

func (l *load) CloseWhenIdle(then func() bool) {
	l.change(func() { l.idle = then })
}

func (l *load) change(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn()
	if l.busy == 0 && l.idle != nil && !l.closed {
		l.closed = l.idle()
	}
}
