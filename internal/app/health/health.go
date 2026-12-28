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

type FailureLog struct {
	mu   sync.Mutex
	kept []Failure
}

func (l *FailureLog) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelError
}

func (l *FailureLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.kept = latest(append(l.kept, Failure{At: r.Time.Round(0), Kind: r.Message}))
	return nil
}

func (l *FailureLog) WithAttrs([]slog.Attr) slog.Handler { return l }

func (l *FailureLog) WithGroup(string) slog.Handler { return l }

func (l *FailureLog) Failures() []Failure {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.kept)
}
