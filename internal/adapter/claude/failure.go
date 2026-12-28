package claude

import (
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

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

const noConversation = "No conversation found with session ID"

var brokenConversation = []string{"prompt_too_long", "request_too_large", "tool_history_mismatch"}

var accountOrOutage = regexp.MustCompile(`Credit balance is too low|You have reached your specified API usage limits|automatic compaction failed: (API Error: (5\d\d |Request rejected \(429\)|Connection )|Not logged in|You've hit your )`)

func (o output) cause() Cause {
	lost := func(text string) bool { return strings.Contains(text, noConversation) }
	switch {
	case slices.Contains(brokenConversation, o.APIError), slices.ContainsFunc(o.Errors, lost):
		return CauseConversation
	case o.TerminalReason == "api_error" && o.APIErrorStatus != http.StatusBadRequest,
		o.APIError == "org_disabled_credential", accountOrOutage.MatchString(o.Result):
		return CauseElsewhere
	}
	return CauseUnknown
}

const (
	exitedBySignal = 128
	notStarted     = "sandbox-exec: execvp() of "
)

var stopSignals = []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGKILL, syscall.SIGTERM}

func exitCause(err error, stderr string) Cause {
	if strings.Contains(stderr, noConversation) {
		return CauseConversation
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || strings.HasPrefix(stderr, notStarted) {
		return CauseElsewhere
	}
	status, _ := exit.Sys().(syscall.WaitStatus)
	if slices.Contains(stopSignals, syscall.Signal(exit.ExitCode()-exitedBySignal)) || slices.Contains(stopSignals, status.Signal()) {
		return CauseElsewhere
	}
	return CauseUnknown
}
