package socket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
)

func Serve(ctx context.Context, path string, handle func(net.Conn) error, log *slog.Logger) error {
	_ = os.Remove(path)
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("listen %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept: %w", err)
		}
		go func() {
			defer func() { _ = conn.Close() }()
			if err := handle(conn); err != nil {
				log.Warn("socket request", "path", path, "err", err)
			}
		}()
	}
}

func Call[Req, Res any](ctx context.Context, path string, req Req) (Res, error) {
	var res Res
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return res, fmt.Errorf("dial %s: %w", path, err)
	}
	defer func() { _ = conn.Close() }()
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

func ServeText[Req any](ctx context.Context, path string, answer func(context.Context, Req) (string, error), log *slog.Logger) error {
	return Serve(ctx, path, func(conn net.Conn) error {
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

func CallText[Req any](ctx context.Context, path string, req Req, w io.Writer) error {
	res, err := Call[Req, textReply](ctx, path, req)
	if err != nil {
		return fmt.Errorf("常駐プロセスに頼めません: %w", err)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	_, err = fmt.Fprintln(w, res.Output)
	return err
}
