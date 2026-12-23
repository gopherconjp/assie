package supervisor

import (
	"context"
	"fmt"
	"io"
	"sync"
)

type Link struct {
	mu     sync.Mutex
	out    io.Writer
	reload *Reload
	start  chan struct{}
	leave  chan struct{}
	orphan chan struct{}
}

func Connect(ctx context.Context, in io.Reader, out io.Writer) (*Link, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	l := &Link{out: out, start: make(chan struct{}), leave: make(chan struct{}), orphan: make(chan struct{})}
	start := sync.OnceFunc(func() { close(l.start) })
	leave := sync.OnceFunc(func() { close(l.leave) })
	go func() {
		defer cancel()
		defer close(l.orphan)
		receive(in, func(m message) {
			switch m.Type {
			case tellStart:
				start()
			case tellLeave:
				leave()
			case tellStop:
				cancel()
			case tellReload:
				l.mu.Lock()
				l.reload = m.Reload
				l.mu.Unlock()
			}
		})
	}()
	return l, ctx
}

func (l *Link) say(m message) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := send(l.out, m); err != nil {
		return fmt.Errorf("tell the supervisor %s: %w", m.Type, err)
	}
	return nil
}

func (l *Link) WaitStart(ctx context.Context, version string) (bool, error) {
	if err := l.say(message{Type: saidReady, Version: version}); err != nil {
		return false, err
	}
	select {
	case <-l.start:
		return true, nil
	case <-ctx.Done():
		return false, nil
	}
}

func (l *Link) Serving() error { return l.say(message{Type: saidServing}) }

func (l *Link) Leaving() error { return l.say(message{Type: saidLeaving}) }

func (l *Link) Fail(err error) error { return l.say(message{Type: saidFailed, Error: err.Error()}) }

func (l *Link) RequestReload() error { return l.say(message{Type: saidReload}) }

func (l *Link) LeaveAsked() <-chan struct{} { return l.leave }

func (l *Link) Orphaned() <-chan struct{} { return l.orphan }

func (l *Link) Reload() *Reload {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reload
}
