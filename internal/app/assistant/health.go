package assistant

import (
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

type HealthSources struct {
	Failures    func() []health.Failure
	ChannelName func(channelID string) string
}

func (a *Assistant) ShowHealth(s HealthSources) { a.process.sources = s }

func (a *Assistant) health() health.Health {
	work := a.work.jobs.view()
	h := health.Health{
		Version:           Version(),
		SupervisorVersion: a.process.supervisorVersion(),
		StartedAt:         localSecond(a.process.startedAt),
		Running:           len(work.running),
		Waiting:           work.waiting,
		Permissions:       work.asking,
		Works:             a.works(work.running),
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

func (a *Assistant) works(running []runningWork) []health.Work {
	works := make([]health.Work, len(running))
	for i, r := range running {
		w := a.workIn(r.lane)
		w.StartedAt, w.Asking = localSecond(r.progress.startedAt), r.progress.asking > 0
		works[i] = w
	}
	return works
}

func (a *Assistant) workIn(l lane) health.Work {
	switch {
	case l.routine != "":
		return health.Work{Kind: health.RoutineWork, Name: l.routine}
	case l.item != 0:
		return health.Work{Kind: health.ItemWork, Item: l.item}
	case l.place == talk.OwnerDM:
		return health.Work{Kind: health.DMWork}
	}
	w := health.Work{Kind: health.ChannelWork}
	if a.process.sources.ChannelName != nil {
		w.Name = a.process.sources.ChannelName(l.place.Channel())
	}
	return w
}

func (a *Assistant) healthFor(t *turn, asked string) health.Health {
	h := a.health()
	if asked != "" && (t.key != asked || t.readByOthers()) {
		h.Works = nil
	}
	return h
}
