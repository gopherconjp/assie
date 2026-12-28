package assistant

import (
	"context"
	"errors"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/store"
)

func (a *Assistant) Decide(untilStop context.Context, id int, act board.Action, reason string) error {
	if untilStop.Err() != nil {
		return errors.New("shutting down")
	}
	it, err := a.cards.Decide(context.WithoutCancel(untilStop), id, act, reason)
	if err != nil {
		return err
	}
	if it.Status == store.StatusRunning && !a.work.Submit(untilStop, workload.Lane{Item: it.ID}, func(ctx context.Context) { a.execute(ctx, it) }) {
		return errors.New("shutting down")
	}
	return nil
}

func (a *Assistant) execute(ctx context.Context, it store.Item) {
	t := a.talks.turns.beginItem(it)
	res, err := a.agent.runTurn(ctx, t, nil, prompt.Execute(it), "")
	a.talks.turns.end(t)
	status, text := store.StatusDone, strings.TrimSpace(res.Text)
	if err != nil {
		status, text = store.StatusFailed, "実行に失敗しました: "+err.Error()
	} else if reason, notDone := strings.CutPrefix(text, prompt.NotDone); notDone {
		status, text = store.StatusFailed, "実行できませんでした: "+strings.TrimSpace(reason)
	}
	it = a.cards.Finish(ctx, it.ID, status, text)
	prefix := "反映しました: "
	if status == store.StatusFailed {
		prefix = ""
	}
	if err := a.chat.Send(ctx, talk.OwnerDM, it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}
