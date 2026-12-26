package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sync"
	"syscall"
	"time"
	"uuid"
)

type Live struct {
	OnTaken  func(id string)
	OnResult func(res Result, err error, more bool)

	timeout time.Duration
	acted   bool

	mu      sync.Mutex
	changed *sync.Cond
	out     bytes.Buffer
	waiting map[string]string
	pushed  []string
	closed  bool
}

func NewLive(timeout time.Duration) *Live {
	l := &Live{
		OnTaken:  func(string) {},
		OnResult: func(Result, error, bool) {},
		timeout:  timeout,
		waiting:  map[string]string{},
	}
	l.changed = sync.NewCond(&l.mu)
	return l
}

func (l *Live) Push(id, text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	key := uuid.New().String()
	l.waiting[key] = id
	l.pushed = append(l.pushed, id)
	l.out.Write(userLine(key, text))
	l.changed.Broadcast()
	return true
}

func (l *Live) Pushed(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.pushed, id)
}

func (l *Live) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	l.changed.Broadcast()
}

func (l *Live) Read(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for l.out.Len() == 0 && !l.closed {
		l.changed.Wait()
	}
	return l.out.Read(p) //nolint:wrapcheck
}

func (l *Live) take(key string) (id string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id, ok = l.waiting[key]
	delete(l.waiting, key)
	return id, ok
}

func (l *Live) closeIfAllTaken() (more bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.waiting) > 0 {
		return true
	}
	l.closed = true
	l.changed.Broadcast()
	return false
}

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

type liveOutput struct {
	live *Live
	tell chan func()
	next func()
	stop func()
	rest []byte
	last []byte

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
		if id, ok := o.live.take(m.UUID); ok {
			o.last = nil
			o.live.acted = true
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
				o.live.acted = true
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
		o.live.acted = true
		more := o.live.closeIfAllTaken()
		if more {
			o.next()
		}
		o.tell <- func() { o.live.OnResult(res, err, more) }
	}
}

func (c CLI) execLive(ctx context.Context, req Request, argv []string) ([]byte, error) {
	defer req.Live.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limit := time.AfterFunc(req.Live.timeout, cancel)
	defer limit.Stop()
	cmd, stderr := commandIn(ctx, req.Dir, req.environ(), argv)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	out := &liveOutput{live: req.Live, tell: make(chan func(), 1000), next: func() { limit.Reset(req.Live.timeout) }, stop: cancel}
	cmd.Stdout = out
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, wrapFailure(err, stderr)
	}
	if err := cmd.Start(); err != nil {
		return nil, wrapFailure(err, stderr)
	}
	go func() {
		defer func() { _ = stdin.Close() }()
		_, _ = io.Copy(stdin, io.MultiReader(bytes.NewReader(userLine(uuid.New().String(), req.Prompt)), req.Live))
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
		return out.last, nil
	}
	if err != nil && ctx.Err() != nil {
		return nil, wrapFailure(err, stderr)
	}
	return out.last, wrapFailure(err, stderr)
}
