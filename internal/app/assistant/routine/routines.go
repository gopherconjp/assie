package routine

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/schedule"
)

type Chat interface {
	Send(ctx context.Context, to talk.Place, replyTo, text string) error
}

type Routines struct {
	Fixed    []config.Routine
	File     *sharedfile.File
	Store    *store.Store
	Chat     Chat
	Log      *slog.Logger
	Now      func() time.Time
	Workload *workload.Workload
	Run      func(ctx context.Context, r config.Routine, gaps []store.Gap)

	caughtUp atomic.Bool
}

type registered struct {
	config.Routine
	spec   schedule.Spec
	source string
}

func (r registered) Key() string {
	return r.spec.Key() + " " + r.Name
}

func register(rs []registered, r config.Routine) (registered, error) {
	spec, err := r.Schedule()
	if err != nil {
		return registered{}, err
	}
	added := registered{Routine: r, spec: spec}
	if slices.ContainsFunc(rs, func(c registered) bool { return c.Key() == added.Key() }) {
		return registered{}, fmt.Errorf("routine %q: duplicate name and schedule", r.Name)
	}
	return added, nil
}

type unreadable struct{ error }

func (rt *Routines) load() ([]registered, []error) {
	rs := []registered{}
	var skipped []error
	add := func(list []config.Routine, source string) {
		for _, r := range list {
			added, err := register(rs, r)
			if err != nil {
				skipped = append(skipped, fmt.Errorf("%s: %w", source, err))
				continue
			}
			added.source = source
			rs = append(rs, added)
		}
	}
	add(rt.Fixed, "config.yaml")
	extra, err := config.LoadRoutines(rt.File.Path)
	if err != nil {
		skipped = append(skipped, unreadable{err})
	}
	add(extra, "routines.yaml")
	return rs, skipped
}

type Entry struct {
	config.Routine
	Source string
	Last   time.Time
}

func (rt *Routines) List() ([]Entry, []error) {
	rs, skipped := rt.load()
	entries := make([]Entry, len(rs))
	rt.Store.View(func(s store.State) {
		for i, r := range rs {
			entries[i] = Entry{Routine: r.Routine, Source: r.source, Last: s.RoutineLast[r.Key()]}
		}
	})
	return entries, skipped
}
