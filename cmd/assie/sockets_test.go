package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gopherconjp/assie/internal/socket"
)

func TestBrokenSocketStopsTheDaemonAndIsReported(t *testing.T) {
	dir, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	broken := errors.New("accept failed")
	hungUp := make(chan struct{})
	socks, err := openSockets(t.Context(), []endpoint{
		{"broken", filepath.Join(dir, "a"), func(context.Context, *socket.Listener) error { return broken }},
		{"healthy", filepath.Join(dir, "b"), func(ctx context.Context, _ *socket.Listener) error {
			<-ctx.Done()
			close(hungUp)
			return nil
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	socks.serve(ctx, cancel)
	<-ctx.Done()
	select {
	case <-hungUp:
		t.Error("the healthy socket was closed before the work ended")
	default:
	}
	if err := socks.close(); !errors.Is(err, broken) {
		t.Errorf("err=%v", err)
	}
	<-hungUp
}
