package ai

import (
	"errors"
	"fmt"
	"testing"
)

func TestCauseOf(t *testing.T) {
	t.Parallel()
	reason := errors.New("too long")
	failure := RunError{Cause: CauseConversation, Err: reason}
	for name, c := range map[string]struct {
		err  error
		want Cause
	}{
		"failed run":  {failure, CauseConversation},
		"wrapped":     {fmt.Errorf("run: %w", failure), CauseConversation},
		"unknown":     {RunError{Err: reason}, CauseUnknown},
		"other error": {reason, CauseElsewhere},
	} {
		if got := CauseOf(c.err); got != c.want {
			t.Errorf("%s: got %d", name, got)
		}
		if !errors.Is(c.err, reason) {
			t.Errorf("%s: lost the reason", name)
		}
	}
	if failure.Error() != "too long" {
		t.Errorf("message=%q", failure.Error())
	}
}
