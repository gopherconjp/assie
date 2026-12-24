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

type Failure struct {
	Cause Cause
	Acted bool
	Err   error
}

func (f Failure) Error() string { return f.Err.Error() }

func (f Failure) Unwrap() error { return f.Err }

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

var (
	stopSignals = []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGKILL, syscall.SIGTERM}
	stopCodes   = []int{129, 130, 137, 143}
)

func exitCause(err error, stderr string) Cause {
	if strings.Contains(stderr, noConversation) {
		return CauseConversation
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return CauseElsewhere
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	if slices.Contains(stopCodes, exit.ExitCode()) || (ok && status.Signaled() && slices.Contains(stopSignals, status.Signal())) {
		return CauseElsewhere
	}
	return CauseUnknown
}
