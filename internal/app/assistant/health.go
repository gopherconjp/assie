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

func (a *Assistant) ShowHealth(s HealthSources) { a.process.sources = s }

func (a *Assistant) health() health.Health {
	h := health.Health{
		Version:           Version(),
		SupervisorVersion: a.process.supervisorVersion(),
		StartedAt:         localSecond(a.process.startedAt),
		Running:           int(a.work.running.Load()),
		Waiting:           int(a.work.waiting.Load()),
	}
	if d := a.process.deploy(); d != nil {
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
	if a.process.sources.Permissions != nil {
		h.Permissions = a.process.sources.Permissions()
	}
	h.Unanswered = h.Permissions + h.Questions + h.Items
	if a.process.sources.Failures != nil {
		h.Errors = a.process.sources.Failures()
	}
	return h
}
