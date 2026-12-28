package assistant

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/routine"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type routines struct {
	routine.Routines
	turns     *turns
	questions *question.Book
	runTurn   turnRunner
}

func (a *Assistant) MarkBehind() { a.routines.MarkBehind() }

func (a *Assistant) MarkCaughtUp() { a.routines.MarkCaughtUp() }

func (rt *routines) run(ctx context.Context, r config.Routine, gaps []store.Gap) {
	t := rt.turns.begin(notTalking, r.Name)
	t.learnDone(rt.questions.Done())
	res, err := rt.runTurn(ctx, t, nil, prompt.Routine(r.Name, r.Prompt, gaps, question.ViewBefore(rt.questions.AskedBy(r.Name))), "")
	rt.turns.end(t)
	var text, unsent string
	if err != nil {
		text = "実行に失敗しました: " + err.Error()
	} else {
		text, unsent = splitReport(res.Text)
	}
	if unsent != "" {
		rt.Log.Info("routine not reported", "name", r.Name, "text", unsent)
	}
	if text == "" {
		return
	}
	if err := rt.Chat.Send(ctx, talk.OwnerDM, "", fmt.Sprintf("【%s】\n%s", r.Name, text)); err != nil {
		rt.Log.Error("routine send", "name", r.Name, "err", err)
	}
}

func splitReport(reply string) (report, unsent string) {
	lines := strings.Split(strings.TrimSpace(reply), "\n")
	marker := func(line string) bool { return strings.TrimSpace(line) == prompt.NoReport }
	quiet := marker(lines[len(lines)-1])
	text := strings.TrimSpace(strings.Join(slices.DeleteFunc(lines, marker), "\n"))
	if quiet {
		return "", text
	}
	return text, ""
}
