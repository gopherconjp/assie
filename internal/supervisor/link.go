package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

type Link struct {
	mu     sync.Mutex
	out    io.Writer
	reload atomic.Pointer[Reload]
	start  chan struct{}
	leave  chan struct{}
	orphan chan struct{}
	events chan json.RawMessage
}

func Connect(ctx context.Context, in io.Reader, out io.Writer) (*Link, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	l := &Link{out: out, start: make(chan struct{}), leave: make(chan struct{}), orphan: make(chan struct{}), events: make(chan json.RawMessage, 1000)}
	start := sync.OnceFunc(func() { close(l.start) })
	leave := sync.OnceFunc(func() { close(l.leave) })
	go func() {
		defer cancel()
		defer close(l.orphan)
		defer close(l.events)
		receive(in, func(m message) {
			switch m.Type {
			case tellStart:
				start()
			case tellLeave:
				leave()
			case tellStop:
				cancel()
			case tellReload:
				l.reload.Store(m.Reload)
			case passEvent:
				select {
				case l.events <- m.Event:
				default:
				}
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

func (l *Link) Fail(err error, stateUnreadable bool) error {
	return l.say(message{Type: saidFailed, Error: err.Error(), StateUnreadable: stateUnreadable})
}

func (l *Link) Pass(event json.RawMessage) error {
	return l.say(message{Type: passEvent, Event: event})
}

func (l *Link) Passed() <-chan json.RawMessage { return l.events }

func (l *Link) RequestReload() error { return l.say(message{Type: saidReload}) }

func (l *Link) LeaveAsked() <-chan struct{} { return l.leave }

func (l *Link) Orphaned() <-chan struct{} { return l.orphan }

func (l *Link) Reload() *Reload { return l.reload.Load() }
