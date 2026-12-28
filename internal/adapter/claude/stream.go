package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"syscall"
	"time"
	"uuid"
)

func userLine(key, text string) []byte {
	b, err := json.Marshal(map[string]any{
		"type": "user", "uuid": key, "parent_tool_use_id": nil,
		"message": map[string]string{"role": "user", "content": text},
	})
	if err != nil {
		panic(fmt.Sprintf("claude: marshal strings: %v", err))
	}
	return append(b, '\n')
}

func sendMessages(w io.Writer, prompt string, live *Live) {
	h, ok := Handover{uuid.New().String(), prompt}, true
	for ok {
		if _, err := w.Write(userLine(h.Key, h.Text)); err != nil {
			return
		}
		h, ok = live.Next()
	}
}

type liveOutput struct {
	live *Live
	tell chan func()
	next func()
	stop func()
	rest []byte
	last []byte

	acted  bool
	broken bool
}

func (o *liveOutput) Write(p []byte) (int, error) {
	o.rest = append(o.rest, p...)
	for {
		line, rest, ok := bytes.Cut(o.rest, []byte("\n"))
		if !ok {
			return len(p), nil
		}
		o.handle(line)
		o.rest = rest
	}
}

func (o *liveOutput) handle(line []byte) {
	var m struct {
		Type     string  `json:"type"`
		UUID     string  `json:"uuid"`
		IsReplay bool    `json:"isReplay"`
		Parent   *string `json:"parent_tool_use_id"`
		Message  struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if o.broken || json.Unmarshal(line, &m) != nil {
		return
	}
	switch {
	case m.Type == "user" && m.IsReplay:
		if id, ok := o.live.Take(m.UUID); ok {
			o.last = nil
			o.acted = true
			o.tell <- func() { o.live.OnTaken(id) }
		}
	case m.Type == "assistant" && m.Parent == nil:
		var blocks []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type == "tool_use" {
				o.acted = true
			}
		}
	case m.Type == "result":
		o.last = bytes.Clone(line)
		res, err := Parse(line)
		if CauseOf(err) == CauseConversation {
			o.broken = true
			o.stop()
			return
		}
		o.acted = true
		more := o.live.CloseIfAllTaken()
		if more {
			o.next()
		}
		o.tell <- func() { o.live.OnResult(res, err, more) }
	}
}

func (c CLI) execLive(ctx context.Context, req Request, argv []string) (stdout []byte, acted bool, err error) {
	defer req.Live.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limit := time.AfterFunc(req.Live.Timeout, cancel)
	defer limit.Stop()
	cmd, stderr := commandIn(ctx, req.Dir, req.environ(), argv)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	out := &liveOutput{live: req.Live, tell: make(chan func(), 1000), next: func() { limit.Reset(req.Live.Timeout) }, stop: cancel}
	cmd.Stdout = out
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, wrapFailure(err, stderr)
	}
	if err = cmd.Start(); err != nil {
		return nil, false, wrapFailure(err, stderr)
	}
	go func() {
		defer func() { _ = stdin.Close() }()
		sendMessages(stdin, req.Prompt, req.Live)
	}()
	told := make(chan struct{})
	go func() {
		defer close(told)
		for tell := range out.tell {
			tell()
		}
	}()
	err = cmd.Wait()
	close(out.tell)
	<-told
	if out.broken {
		return out.last, out.acted, nil
	}
	if err != nil && ctx.Err() != nil {
		return nil, out.acted, wrapFailure(err, stderr)
	}
	return out.last, out.acted, wrapFailure(err, stderr)
}
