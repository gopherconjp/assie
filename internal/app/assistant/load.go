package assistant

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
	l.change(func() { l.busy-- })
}

func (l *load) runWithin(fn func()) {
	if l.enter() {
		defer l.exit()
		fn()
	}
}

func (l *load) closeWhenIdle(then func() bool) {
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

func (a *Assistant) Accept() bool { return a.work.load.enter() }

func (a *Assistant) Release() { a.work.load.exit() }

func (a *Assistant) Go(fn func()) {
	if !a.work.load.enter() {
		return
	}
	go func() {
		defer a.work.load.exit()
		fn()
	}()
}

func (a *Assistant) Stay() { a.work.load.closeWhenIdle(nil) }

func (a *Assistant) LeaveWhenIdle(leave func()) {
	a.work.load.closeWhenIdle(func() bool {
		if err := a.st.Flush(); err != nil {
			a.log.Error("stay until the state is saved", "err", err)
			return false
		}
		leave()
		return true
	})
}
