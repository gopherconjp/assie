package query

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const TurnEnv = "ASSIE_TURN"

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

type MemberArgs struct {
	UserID string `json:"user_id,omitempty"`
}

type FindArgs struct {
	Name string `json:"person,omitempty"`
}

type MarkErrorsArgs struct {
	Status   string   `json:"status,omitempty"`
	ErrorIDs []string `json:"error_ids,omitempty"`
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
	Routines  = "routines"
	Status    = "status"
	Health    = "health"
	Deploy    = "deploy"
	Board     = "board"
	Resend    = "resend"
	Close     = "close"
	Ask       = "ask"
	Questions = "questions"
	Withdraw  = "withdraw"
	Reply     = "reply"

	Members      = "members"
	FindPeople   = "find-people"
	AddMember    = "add-member"
	RemoveMember = "remove-member"

	Errors     = "errors"
	MarkErrors = "mark-errors"

	Notes         = "notes"
	EditNotes     = "edit-notes"
	RoutineItems  = "routine-items"
	AddRoutine    = "add-routine"
	ChangeRoutine = "change-routine"
	RemoveRoutine = "remove-routine"
)

func New(name, turn string, args any) (Query, error) {
	if args == nil {
		return Query{Name: name, Turn: turn}, nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return Query{}, fmt.Errorf("encode %s: %w", name, err)
	}
	return Query{Name: name, Turn: turn, Args: b}, nil
}

func Send(ctx context.Context, path string, q Query, w io.Writer) error {
	return socket.CallText(ctx, path, q, w)
}

func ReadArgs[T any](q Query) (T, error) {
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
