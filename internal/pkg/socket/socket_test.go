package socket

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type question struct {
	Text string `json:"text"`
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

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

func start(t *testing.T, path string, serve func(context.Context, *Listener) error) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := Listen(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		err := serve(ctx, ln)
		ln.Close()
		done <- err
	}()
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
	return stop
}

func TestServeText(t *testing.T) {
	t.Parallel()
	t.Run("text round trip", func(t *testing.T) {
		t.Parallel()
		path := tempSocket(t)
		if err := os.WriteFile(path, []byte("left by a crash"), 0o600); err != nil {
			t.Fatal(err)
		}
		stop := start(t, path, func(ctx context.Context, ln *Listener) error { return ServeText(ctx, ln, answer, quiet()) })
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
	})

	t.Run("broken request is logged and closed", func(t *testing.T) {
		t.Parallel()
		path := tempSocket(t)
		logged := make(lines, 10)
		log := slog.New(slog.NewTextHandler(logged, nil))
		stop := start(t, path, func(ctx context.Context, ln *Listener) error { return ServeText(ctx, ln, answer, log) })
		conn, err := new(net.Dialer).DialContext(t.Context(), "unix", path)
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
	})

	t.Run("stop waits for the reply being written", func(t *testing.T) {
		t.Parallel()
		path := tempSocket(t)
		asked := make(chan struct{})
		var answered atomic.Bool
		stop := start(t, path, func(ctx context.Context, ln *Listener) error {
			return ServeText(ctx, ln, func(ctx context.Context, _ question) (string, error) {
				close(asked)
				<-ctx.Done()
				time.Sleep(100 * time.Millisecond)
				answered.Store(true)
				return "last words", nil
			}, quiet())
		})
		var out bytes.Buffer
		called := make(chan error, 1)
		go func() { called <- CallText(t.Context(), path, question{Text: "x"}, &out) }()
		<-asked
		if err := stop(); err != nil {
			t.Error(err)
		}
		if !answered.Load() {
			t.Error("stopped before the answer was ready")
		}
		if err := <-called; err != nil || out.String() != "last words\n" {
			t.Errorf("out=%q err=%v", out.String(), err)
		}
	})
}

type lines chan string

func (l lines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func TestCall(t *testing.T) {
	t.Parallel()
	path := tempSocket(t)
	stop := start(t, path, func(ctx context.Context, ln *Listener) error {
		return Serve(ctx, ln, func(conn net.Conn) error {
			if _, err := conn.Read(make([]byte, 64)); err != nil {
				return fmt.Errorf("read: %w", err)
			}
			return nil
		}, quiet())
	})
	if _, err := Call[question, question](t.Context(), path, question{Text: "x"}); err == nil || !strings.Contains(err.Error(), "receive") {
		t.Errorf("err=%v", err)
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	t.Run("stop does not wait for peers", func(t *testing.T) {
		t.Parallel()
		for name, handle := range map[string]func(net.Conn) error{
			"silent": func(conn net.Conn) error {
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					return fmt.Errorf("read: %w", err)
				}
				return nil
			},
			"not reading": func(conn net.Conn) error {
				if _, err := conn.Write(make([]byte, 16<<20)); err != nil {
					return fmt.Errorf("write: %w", err)
				}
				return nil
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				path := tempSocket(t)
				handling := make(chan struct{})
				stop := start(t, path, func(ctx context.Context, ln *Listener) error {
					ln.grace = 50 * time.Millisecond
					return Serve(ctx, ln, func(conn net.Conn) error {
						close(handling)
						return handle(conn)
					}, quiet())
				})
				conn, err := new(net.Dialer).DialContext(t.Context(), "unix", path)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = conn.Close() }()
				<-handling
				if err := stop(); err != nil {
					t.Error(err)
				}
			})
		}
	})

	t.Run("reports accept failure", func(t *testing.T) {
		t.Parallel()
		ln, err := Listen(t.Context(), tempSocket(t))
		if err != nil {
			t.Fatal(err)
		}
		ln.Close()
		if err := Serve(t.Context(), ln, func(net.Conn) error { return nil }, quiet()); err == nil || !strings.Contains(err.Error(), "accept") {
			t.Errorf("err=%v", err)
		}
	})
}

func TestListen(t *testing.T) {
	t.Parallel()
	_, err := Listen(t.Context(), filepath.Join(t.TempDir(), "none", "s"))
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Errorf("err=%v", err)
	}
}

func TestCallText(t *testing.T) {
	t.Parallel()
	path := tempSocket(t)
	ln, err := new(net.ListenConfig).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err = CallText(ctx, path, question{Text: "hi"}, io.Discard)
	if _, refused := errors.AsType[RefusalError](err); err == nil || refused {
		t.Errorf("err=%v", err)
	}
}
