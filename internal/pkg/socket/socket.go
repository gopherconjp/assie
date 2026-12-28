package socket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"
)

const replyGrace = 5 * time.Second

type Listener struct {
	ln       net.Listener
	grace    time.Duration
	handling sync.WaitGroup
}

func Listen(ctx context.Context, path string) (*Listener, error) {
	_ = os.Remove(path)
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("chmod %s: %w", path, err)
	}
	return &Listener{ln: ln, grace: replyGrace}, nil
}

func (l *Listener) Close() {
	_ = l.ln.Close()
	l.handling.Wait()
}

func Serve(ctx context.Context, l *Listener, handle func(net.Conn) error, log *slog.Logger) error {
	defer func() { _ = l.ln.Close() }()
	defer context.AfterFunc(ctx, func() { _ = l.ln.Close() })()
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}
		l.handling.Go(func() {
			defer func() { _ = conn.Close() }()
			defer context.AfterFunc(ctx, func() { hangUp(conn, l.grace) })()
			if err := handle(conn); err != nil {
				log.Warn("socket request", "path", l.ln.Addr().String(), "err", err)
			}
		})
	}
}

func hangUp(conn net.Conn, grace time.Duration) {
	now := time.Now()
	_ = conn.SetReadDeadline(now)
	_ = conn.SetWriteDeadline(now.Add(grace))
}

func Call[Req, Res any](ctx context.Context, path string, req Req) (Res, error) {
	var res Res
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return res, fmt.Errorf("dial %s: %w", path, err)
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return res, fmt.Errorf("send: %w", err)
	}
	if err := json.NewDecoder(conn).Decode(&res); err != nil {
		return res, fmt.Errorf("receive: %w", err)
	}
	return res, nil
}

type textReply struct {
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

func ServeText[Req any](ctx context.Context, l *Listener, answer func(context.Context, Req) (string, error), log *slog.Logger) error {
	return Serve(ctx, l, func(conn net.Conn) error {
		var req Req
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			return fmt.Errorf("decode: %w", err)
		}
		var res textReply
		if out, err := answer(ctx, req); err != nil {
			res.Error = err.Error()
		} else {
			res.Output = out
		}
		return json.NewEncoder(conn).Encode(res)
	}, log)
}

type RefusalError string

func (r RefusalError) Error() string { return string(r) }

func CallText[Req any](ctx context.Context, path string, req Req, w io.Writer) error {
	res, err := Call[Req, textReply](ctx, path, req)
	if err != nil {
		return fmt.Errorf("常駐プロセスに頼めません: %w", err)
	}
	if res.Error != "" {
		return RefusalError(res.Error)
	}
	if _, err = fmt.Fprintln(w, res.Output); err != nil {
		return fmt.Errorf("答えを書き出せません: %w", err)
	}
	return nil
}
