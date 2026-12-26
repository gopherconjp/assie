package supervisor

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

type Link struct {
	mu         sync.Mutex
	out        io.Writer
	deploy     atomic.Pointer[Deploy]
	supervisor atomic.Pointer[string]
	start      chan struct{}
	leave      chan bool
	orphan     chan struct{}
}

func Connect(ctx context.Context, in io.Reader, out io.Writer) (*Link, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	l := &Link{out: out, start: make(chan struct{}), leave: make(chan bool, 1), orphan: make(chan struct{})}
	start := sync.OnceFunc(func() { close(l.start) })
	ask := func(leave bool) {
		select {
		case <-l.leave:
		default:
		}
		l.leave <- leave
	}
	go func() {
		defer cancel()
		defer close(l.orphan)
		receive(in, func(m message) {
			switch m.Type {
			case tellStart:
				version := m.Version
				l.supervisor.Store(&version)
				start()
			case tellLeave:
				ask(true)
			case tellStay:
				ask(false)
			case tellStop:
				cancel()
			case tellDeploy:
				l.deploy.Store(m.Deploy)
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

func (l *Link) ReportServing() error { return l.say(message{Type: saidServing}) }

func (l *Link) ReportLeaving() error { return l.say(message{Type: saidLeaving}) }

func (l *Link) Fail(err error, stateUnreadable bool) error {
	return l.say(message{Type: saidFailed, Error: err.Error(), StateUnreadable: stateUnreadable})
}

func (l *Link) RequestDeploy() error { return l.say(message{Type: saidDeploy}) }

func (l *Link) LeaveAsked() <-chan bool { return l.leave }

func (l *Link) Orphaned() <-chan struct{} { return l.orphan }

func (l *Link) SupervisorVersion() string {
	if v := l.supervisor.Load(); v != nil {
		return *v
	}
	return ""
}

func (l *Link) Deploy() *Deploy { return l.deploy.Load() }
