package assistant

import (
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

type HealthSources struct {
	Failures    func() []health.Failure
	Permissions func() int
}

func (a *Assistant) ShowHealth(s HealthSources) { a.sources = s }

func (a *Assistant) health() health.Health {
	h := health.Health{
		Version:           Version(),
		SupervisorVersion: a.supervisorVersion(),
		StartedAt:         localSecond(a.startedAt),
		Running:           int(a.running.Load()),
		Waiting:           int(a.waiting.Load()),
	}
	if d := a.deploy(); d != nil {
		h.Deploy = &health.Deploy{State: d.State, Version: d.Version, At: d.At}
	}
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if it.Status == store.StatusOpen && it.Kind != store.KindInfo {
				h.Items++
			}
		}
		for _, q := range s.Questions {
			if !q.Closed() && question.PlaceOf(q) == talk.OwnerDM {
				h.Questions++
			}
		}
	})
	if a.sources.Permissions != nil {
		h.Permissions = a.sources.Permissions()
	}
	h.Unanswered = h.Permissions + h.Questions + h.Items
	if a.sources.Failures != nil {
		h.Errors = a.sources.Failures()
	}
	return h
}
