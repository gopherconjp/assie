package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func (a *Assistant) ServeQueries(ctx context.Context, l *socket.Listener) error {
	return socket.ServeText(ctx, l, a.answer, a.log)
}

type answerFunc func(ctx context.Context, t *turn, q query.Query) (string, error)

func (a *Assistant) answerers() map[string]answerFunc {
	return map[string]answerFunc{
		query.Routines:  withoutArgs(func(*turn) (string, error) { return indented(a.routines.list()) }),
		query.Status:    withoutArgs(func(*turn) (string, error) { return indented(a.status()) }),
		query.Health:    a.showHealth,
		query.Deploy:    withoutArgs(a.process.deployFor),
		query.Board:     withoutArgs(a.cards.openBoard),
		query.Questions: withoutArgs(a.questions.waitingQuestions),
		query.Resend:    withArgs(a.cards.resendFromAgent),
		query.Close:     withArgs(a.cards.closeFromDM),
		query.Ask:       withArgs(a.questions.postQuestion),
		query.Withdraw:  withArgs(a.questions.withdrawFromAgent),
		query.Reply:     withArgs(replyMidway),

		query.Members:      privately(membersInChannel, withArgs(a.settings.roster.list)),
		query.FindPeople:   privately(membersInChannel, withArgs(a.settings.roster.findPeople)),
		query.AddMember:    withArgs(a.settings.roster.proposeAdding),
		query.RemoveMember: withArgs(a.settings.roster.proposeRemoving),

		query.Errors:     privately(errorsInChannel, withoutArgs(a.process.troubles.list)),
		query.MarkErrors: privately(errorsInChannel, withArgs(a.process.troubles.mark)),

		query.Notes:         showFile(a.files.showNotes),
		query.RoutineItems:  showFile(a.routines.showItems),
		query.EditNotes:     editFile(a.files.editNotes),
		query.AddRoutine:    editFile(a.routines.add),
		query.ChangeRoutine: editFile(a.routines.change),
		query.RemoveRoutine: editFile(a.routines.remove),
	}
}

func (a *Assistant) answer(ctx context.Context, q query.Query) (string, error) {
	answer, ok := a.answerers()[q.Name]
	if !ok {
		return "", fmt.Errorf("常駐プロセスが知らない問い合わせです: %q", q.Name)
	}
	return answer(context.WithoutCancel(ctx), a.talks.turns.of(q.Turn), q)
}

func privately(refusal string, answer answerFunc) answerFunc {
	return func(ctx context.Context, t *turn, q query.Query) (string, error) {
		if t.mayReachOthers(q.Turn) {
			return "", errors.New(refusal)
		}
		return answer(ctx, t, q)
	}
}

func withArgs[T any](answer func(context.Context, *turn, T) (string, error)) answerFunc {
	return func(ctx context.Context, t *turn, q query.Query) (string, error) {
		args, err := query.ReadArgs[T](q)
		if err != nil {
			return "", err
		}
		return answer(ctx, t, args)
	}
}

func withoutArgs(answer func(*turn) (string, error)) answerFunc {
	return withArgs(func(_ context.Context, t *turn, _ struct{}) (string, error) { return answer(t) })
}

func (a *Assistant) showHealth(ctx context.Context, t *turn, q query.Query) (string, error) {
	return withoutArgs(func(t *turn) (string, error) {
		h := a.health()
		if q.Turn != "" && t.mayReachOthers(q.Turn) {
			h.Works = nil
		}
		return indented(h)
	})(ctx, t, q)
}

func indented(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return "", fmt.Errorf("encode: %w", err)
	}
	return string(b), nil
}

type routineView struct {
	Name     string    `json:"name"`
	Every    string    `json:"every,omitempty"`
	AfterGap string    `json:"after_gap,omitempty"`
	At       string    `json:"at,omitempty"`
	Days     []int     `json:"days,omitempty"`
	Last     time.Time `json:"last,omitzero"`
	Source   string    `json:"source"`
}

type routineList struct {
	Routines []routineView `json:"routines"`
	Skipped  []string      `json:"skipped,omitempty"`
}

func (rt *routines) list() routineList {
	rs, skipped := rt.load()
	views := make([]routineView, len(rs))
	rt.st.View(func(s store.State) {
		for i, r := range rs {
			v := routineView{Name: r.Name, At: r.At, Days: r.Days, Last: localSecond(s.RoutineLast[r.Key()]), Source: r.source}
			if r.Every > 0 {
				v.Every = r.Every.String()
			}
			if r.AfterGap > 0 {
				v.AfterGap = r.AfterGap.String()
			}
			views[i] = v
		}
	})
	list := routineList{Routines: views}
	for _, err := range skipped {
		list.Skipped = append(list.Skipped, err.Error())
	}
	return list
}

type statusView struct {
	Version           string    `json:"version"`
	SupervisorVersion string    `json:"supervisor_version"`
	StartedAt         time.Time `json:"started_at"`
	AgentModel        string    `json:"agent_model"`
	ModelSwitched     bool      `json:"agent_model_switched"`
	PermissionMode    string    `json:"permission_mode"`
	ModeSwitched      bool      `json:"permission_mode_switched"`
	AllowedTools      []string  `json:"allowed_tools"`
	ContextCommands   []string  `json:"context_commands"`
	Watch             watchView `json:"watch"`

	Deploy *handover.Status `json:"deploy,omitempty"`
}

type watchView struct {
	GuildID        string   `json:"guild_id"`
	Channels       []string `json:"channels"`
	IgnoreChannels []string `json:"ignore_channels"`
	IgnoreAuthors  []string `json:"ignore_authors"`
}

func (a *Assistant) status() statusView {
	use, d := a.settings.last(), a.cfg.Discord
	return statusView{
		Version:           Version(),
		SupervisorVersion: a.process.supervisorVersion(),
		StartedAt:         localSecond(a.process.startedAt),
		AgentModel:        use.model,
		ModelSwitched:     use.modelSwitched,
		PermissionMode:    use.mode,
		ModeSwitched:      use.modeSwitched,
		AllowedTools:      a.agent.tools(use.allowed),
		ContextCommands:   contextCommandNames(a.cfg.ContextCommands),
		Watch:             watchView{GuildID: d.GuildID, Channels: d.Channels, IgnoreChannels: d.IgnoreChannels, IgnoreAuthors: d.IgnoreAuthors},
		Deploy:            a.process.deploy(),
	}
}

func contextCommandNames(cs []config.ContextCommand) []string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return names
}

const queryPrecision = time.Second

const unknownVersion = "unknown"

func localSecond(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.Local().Truncate(queryPrecision)
}

func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return buildVersion(info)
	}
	return unknownVersion
}

func buildVersion(info *debug.BuildInfo) string {
	return cmp.Or(info.Main.Version, unknownVersion)
}
