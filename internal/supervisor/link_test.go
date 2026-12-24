package supervisor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLinkIgnoresWhatItDoesNotKnow(t *testing.T) {
	in, parent := io.Pipe()
	var out bytes.Buffer
	l, ctx := Connect(t.Context(), in, &out)
	go func() {
		_, _ = io.WriteString(parent, "not json\n{\"type\":\"later\",\"extra\":1}\n{\"type\":\"deploy\",\"deploy\":{\"state\":\"waiting\"}}\n{\"type\":\"start\"}\n{\"type\":\"start\"}\n{\"type\":\"leave\"}\n")
	}()
	if ok, err := l.WaitStart(ctx, "v1"); !ok || err != nil {
		t.Fatalf("started=%v err=%v", ok, err)
	}
	<-l.LeaveAsked()
	if d := l.Deploy(); d == nil || d.State != Waiting {
		t.Errorf("deploy=%+v", d)
	}
	if err := errors.Join(l.Serving(), l.RequestDeploy(), l.Leaving(), l.Fail(errors.New("x"), false)); err != nil {
		t.Fatal(err)
	}
	want := "{\"type\":\"ready\",\"version\":\"v1\"}\n{\"type\":\"serving\"}\n{\"type\":\"deploy\"}\n{\"type\":\"leaving\"}\n{\"type\":\"failed\",\"error\":\"x\"}\n"
	if out.String() != want {
		t.Errorf("said %s", out.String())
	}
	if ctx.Err() != nil {
		t.Error("the worker must keep running while the supervisor is there")
	}
}

func TestLinkKnowsTheVersionOfTheSupervisor(t *testing.T) {
	for said, want := range map[string]string{
		"{\"type\":\"start\",\"version\":\"v1\"}\n": "v1",
		"{\"type\":\"start\"}\n":                    "",
		"":                                          "",
	} {
		l, _ := Connect(t.Context(), strings.NewReader(said), io.Discard)
		<-l.Orphaned()
		if got := l.SupervisorVersion(); got != want {
			t.Errorf("%q: version=%q", said, got)
		}
	}
}

func TestLinkKeepsTheLatestOfLeaveAndStay(t *testing.T) {
	for said, want := range map[string]bool{
		"{\"type\":\"leave\"}\n{\"type\":\"stay\"}\n":                       false,
		"{\"type\":\"leave\"}\n{\"type\":\"stay\"}\n{\"type\":\"leave\"}\n": true,
	} {
		l, _ := Connect(t.Context(), strings.NewReader(said), io.Discard)
		<-l.Orphaned()
		if got := <-l.LeaveAsked(); got != want {
			t.Errorf("%s: leave=%v", said, got)
		}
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
	if err := l.RequestDeploy(); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("err=%v", err)
	}
}
