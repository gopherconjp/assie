package agent

import (
	"errors"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

const (
	maxUnknownFailures = 2

	startedOver   = "前の会話を続けられず新しい会話で答えたので、前の話を覚えていないことがあります。"
	nextIsNew     = "もう一度頼むと、新しい会話で始めます"
	nextContinues = "もう一度頼むと、同じ会話の続きで動きます"

	lostNote     = "前の会話は、途中で続けられなくなった。そこで進んだことは、ここに書かれていない。済んだ作業を繰り返さないよう、動く前に今の状態を確かめる。"
	staleHandoff = "\n前の会話の始めに渡した引き継ぎ（古い）:\n"
)

func (a *Agent) dropIfBroken(where Dest, cause claude.Cause) {
	if cause == claude.CauseElsewhere {
		return
	}
	key := where.stateKey()
	dropped := false
	a.updateSession(func(s *store.State) bool {
		if s.Sessions[key] == "" {
			return false
		}
		s.Failures[key]++
		if cause == claude.CauseUnknown && s.Failures[key] < maxUnknownFailures {
			return true
		}
		delete(s.Sessions, key)
		delete(s.Failures, key)
		s.Lost[key], dropped = true, true
		return true
	})
	if dropped {
		a.log.Warn("dropped a conversation that cannot continue", "where", key)
	}
}

func causeOf(err error) claude.Cause {
	if f, ok := errors.AsType[claude.Failure](err); ok {
		return f.Cause
	}
	return claude.CauseElsewhere
}

func brokeBeforeActing(err error) bool {
	f, ok := errors.AsType[claude.Failure](err)
	return ok && f.Cause == claude.CauseConversation && !f.Acted
}

func (a *Agent) continues(where Dest) bool {
	var session string
	a.st.View(func(s store.State) { session = s.Sessions[where.stateKey()] })
	return session != ""
}

func (a *Agent) toldNew(where Dest) {
	key := where.stateKey()
	a.updateSession(func(s *store.State) bool {
		told := s.Lost[key]
		delete(s.Lost, key)
		return told
	})
}

func lostConversation(handoff string) string {
	if handoff == "" {
		return lostNote
	}
	return lostNote + staleHandoff + handoff
}
