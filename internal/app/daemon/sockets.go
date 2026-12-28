package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/gopherconjp/assie/internal/pkg/socket"
)

type endpoint struct {
	name  string
	path  string
	serve func(context.Context, *socket.Listener) error
}

type sockets struct {
	endpoints []endpoint
	listeners []*socket.Listener
	errs      []error
	serving   sync.WaitGroup
	ctx       context.Context
	hangUp    context.CancelFunc
}

func openSockets(ctx context.Context, endpoints []endpoint) (*sockets, error) {
	s := &sockets{endpoints: endpoints, errs: make([]error, len(endpoints))}
	s.ctx, s.hangUp = context.WithCancel(context.WithoutCancel(ctx))
	for _, e := range endpoints {
		ln, err := socket.Listen(ctx, e.path)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("%s socket: %w", e.name, err), s.close())
		}
		s.listeners = append(s.listeners, ln)
	}
	return s, nil
}

func (s *sockets) serve(stop func()) {
	for i, e := range s.endpoints {
		s.serving.Go(func() {
			if err := e.serve(s.ctx, s.listeners[i]); err != nil {
				s.errs[i] = fmt.Errorf("%s socket: %w", e.name, err)
				stop()
			}
		})
	}
}

func (s *sockets) close() error {
	s.hangUp()
	s.serving.Wait()
	for _, ln := range s.listeners {
		ln.Close()
	}
	return errors.Join(s.errs...)
}
