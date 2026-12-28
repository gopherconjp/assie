package ai

import "errors"

type Cause int

const (
	CauseUnknown Cause = iota
	CauseConversation
	CauseElsewhere
)

type RunError struct {
	Cause Cause
	Acted bool
	Err   error
}

func (f RunError) Error() string { return f.Err.Error() }

func (f RunError) Unwrap() error { return f.Err }

func CauseOf(err error) Cause {
	if f, ok := errors.AsType[RunError](err); ok {
		return f.Cause
	}
	return CauseElsewhere
}
