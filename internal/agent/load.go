package agent

import "sync"

type load struct {
	mu     sync.Mutex
	busy   int
	closed bool
	idle   func() bool
}

func (l *load) enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.busy++
	return true
}

func (l *load) exit() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.busy--
	l.closeIfIdle()
}

func (l *load) during(fn func()) {
	if l.enter() {
		defer l.exit()
		fn()
	}
}

func (l *load) closeWhenIdle(then func() bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.idle = then
	l.closeIfIdle()
}

func (l *load) closeIfIdle() {
	if l.busy == 0 && l.idle != nil && !l.closed {
		l.closed = l.idle()
	}
}

func (a *Agent) Accept() bool { return a.load.enter() }

func (a *Agent) Release() { a.load.exit() }

func (a *Agent) Go(fn func()) {
	if !a.load.enter() {
		return
	}
	go func() {
		defer a.load.exit()
		fn()
	}()
}

func (a *Agent) LeaveWhenIdle(leave func()) {
	a.load.closeWhenIdle(func() bool {
		if err := a.st.Flush(); err != nil {
			a.log.Error("stay until the state is saved", "err", err)
			return false
		}
		leave()
		return true
	})
}
