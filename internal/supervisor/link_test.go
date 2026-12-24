package supervisor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestLinkIgnoresWhatItDoesNotKnow(t *testing.T) {
	in, parent := io.Pipe()
	var out bytes.Buffer
	l, ctx := Connect(t.Context(), in, &out)
	go func() {
		_, _ = io.WriteString(parent, "not json\n{\"type\":\"later\",\"extra\":1}\n{\"type\":\"reload\",\"reload\":{\"state\":\"waiting\"}}\n{\"type\":\"start\"}\n{\"type\":\"start\"}\n{\"type\":\"leave\"}\n")
	}()
	if ok, err := l.WaitStart(ctx, "v1"); !ok || err != nil {
		t.Fatalf("started=%v err=%v", ok, err)
	}
	<-l.LeaveAsked()
	if r := l.Reload(); r == nil || r.State != Waiting {
		t.Errorf("reload=%+v", r)
	}
	if err := errors.Join(l.Serving(), l.RequestReload(), l.Leaving(), l.Fail(errors.New("x"), false)); err != nil {
		t.Fatal(err)
	}
	want := "{\"type\":\"ready\",\"version\":\"v1\"}\n{\"type\":\"serving\"}\n{\"type\":\"reload\"}\n{\"type\":\"leaving\"}\n{\"type\":\"failed\",\"error\":\"x\"}\n"
	if out.String() != want {
		t.Errorf("said %s", out.String())
	}
	if ctx.Err() != nil {
		t.Error("the worker must keep running while the supervisor is there")
	}
}

func TestLinkStopsWithTheSupervisor(t *testing.T) {
	in, parent := io.Pipe()
	l, ctx := Connect(t.Context(), in, io.Discard)
	go func() { _, _ = io.WriteString(parent, "{\"type\":\"stop\"}\n") }()
	if ok, err := l.WaitStart(ctx, "v1"); ok || err != nil {
		t.Errorf("started=%v err=%v", ok, err)
	}
	select {
	case <-l.Orphaned():
		t.Error("the supervisor is still there")
	default:
	}
	_ = parent.Close()
	select {
	case <-l.Orphaned():
	case <-time.After(5 * time.Second):
		t.Error("the end of the supervisor must be noticed")
	}
}

type closedPipe struct{}

func (closedPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestLinkReportsAClosedPipe(t *testing.T) {
	in, _ := io.Pipe()
	l, ctx := Connect(context.WithoutCancel(t.Context()), in, closedPipe{})
	if _, err := l.WaitStart(ctx, "v1"); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("err=%v", err)
	}
	if err := l.RequestReload(); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("err=%v", err)
	}
}
