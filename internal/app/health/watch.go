package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"
)

const (
	every       = 30 * time.Second
	sleptAfter  = 3 * every
	stoppedFor  = 5 * time.Minute
	swapLimit   = 10 * time.Minute
	callTimeout = 10 * time.Second
	startWait   = 2 * time.Minute
	startEvery  = 5 * time.Second

	stoppedKind = "常駐プロセスの停止"
)

const RecordName = "watch.json"

var (
	ErrReplaced     = errors.New("the daemon has been replaced")
	errBrokenRecord = errors.New("parse the watch record")
)

type State string

const (
	Up     State = "up"
	Silent State = "silent"
	Down   State = "down"
)

type Report struct {
	State     State     `json:"state"`
	LastAlive time.Time `json:"last_alive,omitzero"`
	Health    *Health   `json:"health,omitempty"`
	Errors    []Failure `json:"errors,omitempty"`
}

type Watcher struct {
	Path     string
	Probe    func(ctx context.Context) (*Health, error)
	Restart  func(ctx context.Context) error
	Swapping func() bool
	Notify   func(ctx context.Context, text string) error
	Publish  func(ctx context.Context, r Report) error
	Log      *slog.Logger

	saved     record
	health    *Health
	silent    time.Time
	lastProbe time.Time
	first     time.Time
}

type record struct {
	LastAlive time.Time `json:"last_alive,omitzero"`
	Restarted bool      `json:"restarted,omitempty"`
	GaveUp    bool      `json:"gave_up,omitempty"`
	Notices   []string  `json:"notices,omitempty"`
	Errors    []Failure `json:"errors,omitempty"`
}

func (w *Watcher) Run(ctx context.Context) error {
	if err := w.load(); err != nil {
		return err
	}
	for {
		w.check(ctx)
		if w.replaced() {
			return ErrReplaced
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

func (w *Watcher) replaced() bool {
	if w.health == nil || w.health.StartedAt.IsZero() {
		return false
	}
	if w.first.IsZero() {
		w.first = w.health.StartedAt
	}
	return !w.health.StartedAt.Equal(w.first) && !w.Swapping()
}

func (w *Watcher) load() error {
	saved, err := readRecord(w.Path)
	if errors.Is(err, errBrokenRecord) {
		w.Log.Warn("the watch record is broken, starting over", "err", err)
		err = nil
	}
	w.saved = saved
	return err
}

func readRecord(path string) (record, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, nil
	}
	if err != nil {
		return record{}, fmt.Errorf("read the watch record: %w", err)
	}
	var r record
	if err := json.Unmarshal(b, &r); err != nil {
		return record{}, fmt.Errorf("%w: %w", errBrokenRecord, err)
	}
	return r, nil
}

func RecordedFailures(path string) ([]Failure, error) {
	r, err := readRecord(path)
	return r.Errors, err
}

func (w *Watcher) save() {
	b, err := json.Marshal(w.saved)
	if err == nil {
		tmp := w.Path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, w.Path)
		}
	}
	if err != nil {
		w.Log.Error("save the watch record", "err", err)
	}
}

func (w *Watcher) check(ctx context.Context) {
	if !w.probe(ctx) && ctx.Err() == nil && w.stopped() && !w.saved.GaveUp {
		w.recover(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	w.notify(ctx)
	w.publish(ctx)
	w.save()
}

func (w *Watcher) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	h, err := w.Probe(ctx)
	now := time.Now().Round(0)
	slept := now.Sub(w.lastProbe) > sleptAfter
	w.lastProbe = now
	if err != nil {
		w.Log.Warn("no answer from the daemon", "err", err)
		if slept || w.silent.IsZero() || now.Before(w.silent) {
			w.silent = now
		}
		return false
	}
	w.onAnswer(h, now)
	return true
}

func (w *Watcher) onAnswer(h *Health, now time.Time) {
	switch {
	case w.saved.GaveUp:
		w.tell("常駐プロセスが復旧しました。")
	case w.saved.Restarted:
		w.tell("常駐プロセスが止まっていたので、再起動しました。" + w.lastAlive())
	}
	w.saved.Restarted, w.saved.GaveUp = false, false
	w.saved.LastAlive, w.silent, w.health = now, time.Time{}, h
	if h != nil {
		w.collect(h.Errors)
	}
}

func (w *Watcher) collect(found []Failure) {
	w.saved.Errors = MergeFailures(w.saved.Errors, found)
}

func (w *Watcher) stopped() bool {
	limit := stoppedFor
	if w.Swapping() {
		limit = swapLimit
	}
	return w.lastProbe.Sub(w.silent) >= limit
}

func (w *Watcher) recover(ctx context.Context) {
	var err error
	if !w.saved.Restarted {
		w.Log.Error("the daemon has stopped, restarting it", "since", w.silent)
		w.saved.Restarted = true
		w.collect([]Failure{{At: w.silent, Kind: stoppedKind}})
		w.save()
		w.publish(ctx)
		if err = w.Restart(ctx); err != nil {
			w.Log.Error("restart the daemon", "err", err)
		}
		if w.awaitStart(ctx) || ctx.Err() != nil {
			return
		}
	}
	w.saved.GaveUp = true
	text := "常駐プロセスが止まっています。再起動しても戻りません。" + w.lastAlive() + "\nMac で `launchctl print` とログ（agent.log）を確かめてください。戻ったら知らせます。"
	if err != nil {
		text += "\nエラー: " + err.Error()
	}
	w.tell(text)
}

func (w *Watcher) awaitStart(ctx context.Context) bool {
	limit, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	for {
		if w.probe(limit) {
			return true
		}
		select {
		case <-limit.Done():
			return false
		case <-time.After(startEvery):
		}
	}
}

func (w *Watcher) lastAlive() string {
	if w.saved.LastAlive.IsZero() {
		return ""
	}
	return "最後に応答があったのは " + w.saved.LastAlive.Local().Format("1/2 15:04") + " です。"
}

func (w *Watcher) tell(text string) {
	w.saved.Notices = append(w.saved.Notices, text)
	w.save()
}

func (w *Watcher) notify(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	for len(w.saved.Notices) > 0 {
		if err := w.Notify(ctx, w.saved.Notices[0]); err != nil {
			w.Log.Error("send a notice", "err", err)
			return
		}
		w.saved.Notices = w.saved.Notices[1:]
		w.save()
	}
}

func (w *Watcher) publish(ctx context.Context) {
	if w.Publish == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	r := Report{State: Up, LastAlive: w.saved.LastAlive, Health: w.health, Errors: withStatus(w.saved.Errors)}
	switch {
	case w.saved.Restarted:
		r.State = Down
	case !w.silent.IsZero():
		r.State = Silent
	}
	if r.Health != nil {
		h := *r.Health
		h.Errors = nil
		r.Health = &h
	}
	if err := w.Publish(ctx, r); err != nil {
		w.Log.Warn("publish the state", "err", err)
	}
}
