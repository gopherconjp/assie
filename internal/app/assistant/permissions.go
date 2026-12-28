package assistant

import (
	"context"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
)

type turnAsker struct {
	a     *Assistant
	asker permission.Asker
}

func (r turnAsker) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	var from workload.Lane
	if t, ok := r.a.talks.turns.find(req.Turn); ok {
		req.From, from = t.name, t.lane
	}
	to, _ := r.a.PermissionPlace(req.Turn, req.ToolName, req.Input)
	defer r.a.work.GiveRoomWhileAsking(from, to == talk.OwnerDM)()
	return r.asker.AskPermission(ctx, req)
}

func (a *Assistant) AskFromTurns(asker permission.Asker) permission.Asker {
	return turnAsker{a, asker}
}

func (a *Assistant) PermissionPlace(turnKey, tool string, input []byte) (to talk.Place, requestID string) {
	t, ok := a.talks.turns.find(turnKey)
	if !ok || t.request.Place.Guest() || t.request.ID == "" || !a.IsMember(t.member()) || a.agent.limits.OnlyOwnerAllows(tool, input) {
		return talk.OwnerDM, ""
	}
	return t.request.Place, t.request.ID
}
