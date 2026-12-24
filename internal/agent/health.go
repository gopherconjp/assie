package agent

import (
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/watch"
)

type HealthSources struct {
	Failures    func() []watch.Failure
	Permissions func() int
}

func (a *Agent) ShowHealth(s HealthSources) { a.sources = s }

func (a *Agent) health() watch.Health {
	h := watch.Health{
		Version:           Version(),
		SupervisorVersion: a.supervisorVersion(),
		StartedAt:         localSecond(a.startedAt),
		Running:           int(a.running.Load()),
		Waiting:           int(a.waiting.Load()),
	}
	if d := a.deploy(); d != nil {
		h.Deploy = &watch.Deploy{State: d.State, Version: d.Version, At: d.At}
	}
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if it.Status == store.StatusOpen && it.Kind != store.KindInfo {
				h.Unanswered++
			}
		}
		for _, q := range s.Questions {
			if !q.Closed() && QuestionDest(q) == OwnerDM {
				h.Unanswered++
			}
		}
	})
	if a.sources.Permissions != nil {
		h.Unanswered += a.sources.Permissions()
	}
	if a.sources.Failures != nil {
		h.Errors = a.sources.Failures()
	}
	return h
}
