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

type answerFunc func(ctx context.Context, a *Assistant, t *turn, q query.Query) (string, error)

var answerers = map[string]answerFunc{
	query.Routines:  withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.routineList()) }),
	query.Status:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.status()) }),
	query.Health:    showHealth,
	query.Deploy:    withoutArgs((*Assistant).requestDeploy),
	query.Board:     withoutArgs((*Assistant).openBoard),
	query.Questions: withoutArgs((*Assistant).waitingQuestions),
	query.Resend:    withArgs((*Assistant).resendFromAgent),
	query.Close:     withArgs((*Assistant).closeFromDM),
	query.Ask:       withArgs((*Assistant).postQuestion),
	query.Withdraw:  withArgs((*Assistant).withdraw),
	query.Reply:     withArgs((*Assistant).replyMidway),

	query.Members:      privately(membersInChannel, withArgs((*Assistant).listMembers)),
	query.FindPeople:   privately(membersInChannel, withArgs((*Assistant).findPeople)),
	query.AddMember:    withArgs((*Assistant).proposeAdding),
	query.RemoveMember: withArgs((*Assistant).proposeRemoving),

	query.Errors:     privately(errorsInChannel, withoutArgs((*Assistant).listErrors)),
	query.MarkErrors: privately(errorsInChannel, withArgs((*Assistant).markErrors)),

	query.Notes:         showFile((*Assistant).showNotes),
	query.RoutineItems:  showFile((*Assistant).showRoutineItems),
	query.EditNotes:     editFile((*Assistant).editNotes),
	query.AddRoutine:    editFile((*Assistant).addRoutine),
	query.ChangeRoutine: editFile((*Assistant).changeRoutine),
	query.RemoveRoutine: editFile((*Assistant).removeRoutine),
}

func (a *Assistant) answer(ctx context.Context, q query.Query) (string, error) {
	answer, ok := answerers[q.Name]
	if !ok {
		return "", fmt.Errorf("常駐プロセスが知らない問い合わせです: %q", q.Name)
	}
	return answer(context.WithoutCancel(ctx), a, a.talks.turns.of(q.Turn), q)
}

func privately(refusal string, answer answerFunc) answerFunc {
	return func(ctx context.Context, a *Assistant, t *turn, q query.Query) (string, error) {
		if t.mayReachOthers(q.Turn) {
			return "", errors.New(refusal)
		}
		return answer(ctx, a, t, q)
	}
}

func withArgs[T any](answer func(*Assistant, context.Context, *turn, T) (string, error)) answerFunc {
	return func(ctx context.Context, a *Assistant, t *turn, q query.Query) (string, error) {
		args, err := query.ReadArgs[T](q)
		if err != nil {
			return "", err
		}
		return answer(a, ctx, t, args)
	}
}

func withoutArgs(answer func(*Assistant, *turn) (string, error)) answerFunc {
	return withArgs(func(a *Assistant, _ context.Context, t *turn, _ struct{}) (string, error) { return answer(a, t) })
}

func showHealth(ctx context.Context, a *Assistant, t *turn, q query.Query) (string, error) {
	return withoutArgs(func(a *Assistant, t *turn) (string, error) {
		h := a.health()
		if q.Turn != "" && t.mayReachOthers(q.Turn) {
			h.Works = nil
		}
		return indented(h)
	})(ctx, a, t, q)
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

func (a *Assistant) routineList() routineList {
	rs, skipped := a.routines()
	views := make([]routineView, len(rs))
	a.st.View(func(s store.State) {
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

const deployAccepted = "入れ替えを受け付けました。新しい版の準備ができて、動いている作業と待っている依頼がなくなったら切り替わります。待たずに続けてかまいません。進み具合と失敗の理由は assie status の deploy に出ます。"

func (a *Assistant) requestDeploy(t *turn) (string, error) {
	if t.key != "" && t.member() != "" {
		return "", errors.New("オーナーではない人の依頼からは、常駐プロセスを入れ替えられません")
	}
	return a.process.requestDeploy()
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
