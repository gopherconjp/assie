package health

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

type Health struct {
	Version           string    `json:"version"`
	SupervisorVersion string    `json:"supervisor_version"`
	StartedAt         time.Time `json:"started_at"`
	Deploy            *Deploy   `json:"deploy,omitempty"`
	Running           int       `json:"running"`
	Waiting           int       `json:"waiting"`
	Unanswered        int       `json:"unanswered"`
	Permissions       int       `json:"permissions"`
	Questions         int       `json:"questions"`
	Items             int       `json:"items"`
	Works             []Work    `json:"works,omitempty"`
	Errors            []Failure `json:"errors,omitempty"`
}

type WorkKind string

const (
	DMWork      WorkKind = "dm"
	ChannelWork WorkKind = "channel"
	RoutineWork WorkKind = "routine"
	ItemWork    WorkKind = "item"
)

type Work struct {
	Kind      WorkKind  `json:"kind"`
	Name      string    `json:"name,omitempty"`
	Item      int       `json:"item,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Asking    bool      `json:"asking"`
}

type Deploy struct {
	State   string    `json:"state"`
	Version string    `json:"version,omitempty"`
	At      time.Time `json:"at"`
}

type Failure struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
}

const keepFailures = 20

func latest(fs []Failure) []Failure {
	return fs[max(0, len(fs)-keepFailures):]
}

type failures struct {
	mu   sync.Mutex
	kept []Failure
}

type FailureLog struct {
	slog.Handler
	failures *failures
}

func NewFailureLog(next slog.Handler) *FailureLog {
	return &FailureLog{Handler: next, failures: &failures{}}
}

func (l *FailureLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		l.failures.mu.Lock()
		l.failures.kept = latest(append(l.failures.kept, Failure{At: r.Time.Round(0), Kind: r.Message}))
		l.failures.mu.Unlock()
	}
	return l.Handler.Handle(ctx, r) //nolint:wrapcheck
}

func (l *FailureLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &FailureLog{Handler: l.Handler.WithAttrs(attrs), failures: l.failures}
}

func (l *FailureLog) WithGroup(name string) slog.Handler {
	return &FailureLog{Handler: l.Handler.WithGroup(name), failures: l.failures}
}

func (l *FailureLog) Failures() []Failure {
	l.failures.mu.Lock()
	defer l.failures.mu.Unlock()
	return slices.Clone(l.failures.kept)
}
