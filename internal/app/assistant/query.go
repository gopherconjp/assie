package assistant

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"time"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

type Query struct {
	Name string          `json:"name"`
	Turn string          `json:"turn,omitempty"`
	Args json.RawMessage `json:",embed"`
}

type ResendArgs struct {
	ItemIDs []int `json:"item_ids,omitempty"`
	All     bool  `json:"all,omitempty"`
}

type CloseArgs struct {
	ItemID int    `json:"item_id,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type AskArgs struct {
	Text      string         `json:"text,omitempty"`
	Options   []store.Option `json:"options,omitempty"`
	Recommend int            `json:"recommend,omitempty"`
	Then      string         `json:"then,omitempty"`
	Replace   []int          `json:"question_ids,omitempty"`
}

type WithdrawArgs struct {
	QuestionIDs []int `json:"question_ids,omitempty"`
}

type ReplyArgs struct {
	MessageID string `json:"message_id,omitempty"`
	Text      string `json:"text,omitempty"`
}

type EditNotesArgs struct {
	Version string `json:"version,omitempty"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
}

type AddRoutineArgs struct {
	Version string         `json:"version,omitempty"`
	Routine config.Routine `json:"routine,omitzero"`
}

type ChangeRoutineArgs struct {
	Version string         `json:"version,omitempty"`
	Number  int            `json:"number,omitempty"`
	Current string         `json:"current,omitempty"`
	Routine config.Routine `json:"routine,omitzero"`
}

type RemoveRoutineArgs struct {
	Version string `json:"version,omitempty"`
	Number  int    `json:"number,omitempty"`
	Current string `json:"current,omitempty"`
}

const (
	QueryRoutines  = "routines"
	QueryStatus    = "status"
	QueryHealth    = "health"
	QueryDeploy    = "deploy"
	QueryBoard     = "board"
	QueryResend    = "resend"
	QueryClose     = "close"
	QueryAsk       = "ask"
	QueryQuestions = "questions"
	QueryWithdraw  = "withdraw"
	QueryReply     = "reply"

	QueryNotes         = "notes"
	QueryEditNotes     = "edit-notes"
	QueryRoutineItems  = "routine-items"
	QueryAddRoutine    = "add-routine"
	QueryChangeRoutine = "change-routine"
	QueryRemoveRoutine = "remove-routine"
)

func NewQuery(name string, args any) (Query, error) {
	if args == nil {
		return Query{Name: name}, nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return Query{}, fmt.Errorf("encode %s: %w", name, err)
	}
	return Query{Name: name, Args: b}, nil
}

func Ask(ctx context.Context, path string, q Query, w io.Writer) error {
	return socket.CallText(ctx, path, q, w)
}

func (a *Assistant) ServeQueries(ctx context.Context, l *socket.Listener) error {
	return socket.ServeText(ctx, l, a.answer, a.log)
}

type answerFunc func(ctx context.Context, a *Assistant, t *turn, q Query) (string, error)

var answerers = map[string]answerFunc{
	QueryRoutines:  withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.routineList()) }),
	QueryStatus:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.status()) }),
	QueryHealth:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return indented(a.health()) }),
	QueryDeploy:    withoutArgs(func(a *Assistant, _ *turn) (string, error) { return a.requestDeploy() }),
	QueryBoard:     withoutArgs((*Assistant).openBoard),
	QueryQuestions: withoutArgs((*Assistant).waitingQuestions),
	QueryResend:    withArgs((*Assistant).resendFromAgent),
	QueryClose:     withArgs((*Assistant).closeFromDM),
	QueryAsk:       withArgs((*Assistant).postQuestion),
	QueryWithdraw:  withArgs((*Assistant).withdraw),
	QueryReply:     withArgs((*Assistant).replyMidway),

	QueryNotes:         showFile((*Assistant).showNotes),
	QueryRoutineItems:  showFile((*Assistant).showRoutineItems),
	QueryEditNotes:     editFile((*Assistant).editNotes),
	QueryAddRoutine:    editFile((*Assistant).addRoutine),
	QueryChangeRoutine: editFile((*Assistant).changeRoutine),
	QueryRemoveRoutine: editFile((*Assistant).removeRoutine),
}

func (a *Assistant) answer(ctx context.Context, q Query) (string, error) {
	answer, ok := answerers[q.Name]
	if !ok {
		return "", fmt.Errorf("常駐プロセスが知らない問い合わせです: %q", q.Name)
	}
	return answer(context.WithoutCancel(ctx), a, a.turns.of(q.Turn), q)
}

func withArgs[T any](answer func(*Assistant, context.Context, *turn, T) (string, error)) answerFunc {
	return func(ctx context.Context, a *Assistant, t *turn, q Query) (string, error) {
		args, err := readArgs[T](q)
		if err != nil {
			return "", err
		}
		return answer(a, ctx, t, args)
	}
}

func withoutArgs(answer func(*Assistant, *turn) (string, error)) answerFunc {
	return withArgs(func(a *Assistant, _ context.Context, t *turn, _ struct{}) (string, error) { return answer(a, t) })
}

func readArgs[T any](q Query) (T, error) {
	var args T
	if len(q.Args) == 0 {
		return args, nil
	}
	d := json.NewDecoder(bytes.NewReader(q.Args))
	d.DisallowUnknownFields()
	if err := d.Decode(&args); err != nil {
		return args, fmt.Errorf("%s の引数を読めません: %w", q.Name, err)
	}
	return args, nil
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
