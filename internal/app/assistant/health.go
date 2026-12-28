package assistant

import (
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

type HealthSources struct {
	Failures    func() []health.Failure
	ChannelName func(channelID string) string
}

func (a *Assistant) ShowHealth(s HealthSources) { a.process.sources = s }

func (a *Assistant) health() health.Health {
	work := a.work.View()
	h := health.Health{
		Version:           Version(),
		SupervisorVersion: a.process.supervisorVersion(),
		StartedAt:         localSecond(a.process.startedAt),
		Running:           len(work.Running),
		Waiting:           work.Waiting,
		Permissions:       work.AskingOwner,
		Works:             a.works(work.Running),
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
	h.Unanswered = h.Permissions + h.Questions + h.Items
	if a.process.sources.Failures != nil {
		h.Errors = a.process.sources.Failures()
	}
	return h
}

func (a *Assistant) works(running []workload.Running) []health.Work {
	works := make([]health.Work, len(running))
	for i, r := range running {
		w := a.workIn(r.Lane)
		w.StartedAt, w.Asking = localSecond(r.StartedAt), r.AskingOwner
		works[i] = w
	}
	return works
}

func (a *Assistant) workIn(l workload.Lane) health.Work {
	switch {
	case l.Routine != "":
		return health.Work{Kind: health.RoutineWork, Name: l.Routine}
	case l.Place == talk.OwnerDM:
		return health.Work{Kind: health.DMWork}
	case l.Place == talk.Place{}:
		return health.Work{Kind: health.ItemWork, Item: l.Item}
	}
	w := health.Work{Kind: health.ChannelWork}
	if a.process.sources.ChannelName != nil {
		w.Name = a.process.sources.ChannelName(l.Place.Channel())
	}
	return w
}
