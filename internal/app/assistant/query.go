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
	query.Health:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.health()) }),
	query.Deploy:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return a.requestDeploy() }),
	query.Board:     withoutArgs((*Assistant).openBoard),
	query.Questions: withoutArgs((*Assistant).waitingQuestions),
	query.Resend:    withArgs((*Assistant).resendFromAgent),
	query.Close:     withArgs((*Assistant).closeFromDM),
	query.Ask:       withArgs((*Assistant).postQuestion),
	query.Withdraw:  withArgs((*Assistant).withdraw),
	query.Reply:     withArgs((*Assistant).replyMidway),

	query.Members:      withArgs((*Assistant).listMembers),
	query.FindPeople:   withArgs((*Assistant).findPeople),
	query.AddMember:    withArgs((*Assistant).proposeAdding),
	query.RemoveMember: withArgs((*Assistant).proposeRemoving),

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
	return answer(context.WithoutCancel(ctx), a, a.turns.of(q.Turn), q)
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

func (a *Assistant) requestDeploy() (string, error) {
	if a.link == nil {
		return "", errors.New("入れ替えを受け付けられません。launchd から再起動してください")
	}
	if err := a.link.RequestDeploy(); err != nil {
		return "", fmt.Errorf("入れ替えを受け付けられません: %w", err)
	}
	return deployAccepted, nil
}

func (a *Assistant) deploy() *handover.Status {
	if a.link == nil {
		return nil
	}
	d := a.link.Deploy()
	if d == nil {
		return nil
	}
	shown := *d
	shown.At = localSecond(d.At)
	return &shown
}

func (a *Assistant) supervisorVersion() string {
	if a.link == nil {
		return ""
	}
	return a.link.SupervisorVersion()
}

func (a *Assistant) status() statusView {
	allowed, mode := a.permissions.last()
	d := a.cfg.Discord
	model, modelSwitched := a.effective(settingModel, a.cfg.Claude.AgentModel)
	mode, modeSwitched := a.effective(settingMode, mode)
	return statusView{
		Version:           Version(),
		SupervisorVersion: a.supervisorVersion(),
		StartedAt:         localSecond(a.startedAt),
		AgentModel:        model,
		ModelSwitched:     modelSwitched,
		PermissionMode:    mode,
		ModeSwitched:      modeSwitched,
		AllowedTools:      a.agentTools(allowed),
		ContextCommands:   contextCommandNames(a.cfg.ContextCommands),
		Watch:             watchView{GuildID: d.GuildID, Channels: d.Channels, IgnoreChannels: d.IgnoreChannels, IgnoreAuthors: d.IgnoreAuthors},
		Deploy:            a.deploy(),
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
