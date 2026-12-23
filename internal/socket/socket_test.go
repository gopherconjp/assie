package socket

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type question struct {
	Text string `json:"text"`
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func tempSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

func answer(_ context.Context, q question) (string, error) {
	if q.Text == "bad" {
		return "ignored", errors.New("答えられません")
	}
	return "re: " + q.Text, nil
}

func start(t *testing.T, path string, serve func(context.Context) error) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx) }()
	stop = func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			return errors.New("Serve did not return")
		}
	}
	t.Cleanup(cancel)
	for range 200 {
		if conn, err := net.Dial("unix", path); err == nil {
			_ = conn.Close()
			return stop
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("socket not ready")
	return nil
}

func TestTextRoundTrip(t *testing.T) {
	path := tempSocket(t)
	if err := os.WriteFile(path, []byte("left by a crash"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := start(t, path, func(ctx context.Context) error { return ServeText(ctx, path, answer, quiet()) })
	for range 2 {
		var out bytes.Buffer
		if err := CallText(t.Context(), path, question{Text: "hi"}, &out); err != nil || out.String() != "re: hi\n" {
			t.Errorf("out=%q err=%v", out.String(), err)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info, err)
	}
	var out bytes.Buffer
	if err := CallText(t.Context(), path, question{Text: "bad"}, &out); err == nil || err.Error() != "答えられません" || out.Len() != 0 {
		t.Errorf("out=%q err=%v", out.String(), err)
	}
	if err := stop(); err != nil {
		t.Errorf("stop: %v", err)
	}
	if err := CallText(t.Context(), path, question{}, io.Discard); err == nil || !strings.Contains(err.Error(), "常駐プロセスに頼めません: dial") {
		t.Errorf("after stop: %v", err)
	}
}

type lines chan string

func (l lines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func TestBrokenRequestIsLoggedAndClosed(t *testing.T) {
	path := tempSocket(t)
	logged := make(lines, 10)
	log := slog.New(slog.NewTextHandler(logged, nil))
	stop := start(t, path, func(ctx context.Context) error { return ServeText(ctx, path, answer, log) })
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("broken\n")); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(conn); err != nil || len(b) != 0 {
		t.Errorf("reply=%q err=%v", b, err)
	}
	for line := ""; !strings.Contains(line, "invalid character"); {
		select {
		case line = <-logged:
		case <-time.After(5 * time.Second):
			t.Fatal("broken request is not logged")
		}
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}

func TestCallReportsClosedConnection(t *testing.T) {
	path := tempSocket(t)
	stop := start(t, path, func(ctx context.Context) error {
		return Serve(ctx, path, func(conn net.Conn) error {
			_, err := conn.Read(make([]byte, 64))
			return err
		}, quiet())
	})
	if _, err := Call[question, question](t.Context(), path, question{Text: "x"}); err == nil || !strings.Contains(err.Error(), "receive") {
		t.Errorf("err=%v", err)
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}

func TestServeReportsBadPath(t *testing.T) {
	err := Serve(t.Context(), filepath.Join(t.TempDir(), "none", "s"), func(net.Conn) error { return nil }, quiet())
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Errorf("err=%v", err)
	}
}
