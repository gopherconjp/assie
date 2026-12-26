package assistant

import (
	"errors"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	maxUnknownFailures = 2

	startedOver   = "前の会話を続けられず新しい会話で答えたので、前の話を覚えていないことがあります。"
	nextIsNew     = "もう一度頼むと、新しい会話で始めます"
	nextContinues = "もう一度頼むと、同じ会話の続きで動きます"

	lostNote     = "前の会話は、途中で続けられなくなった。そこで進んだことは、ここに書かれていない。済んだ作業を繰り返さないよう、動く前に今の状態を確かめる。"
	staleHandoff = "\n前の会話の始めに渡した引き継ぎ（古い）:\n"
)

func (a *Assistant) dropIfBroken(where talk.Place, cause claude.Cause) (continues bool) {
	key := where.Key()
	dropped := false
	a.updateSession(func(s *store.State) bool {
		continues = s.Sessions[key] != ""
		if !continues || cause == claude.CauseElsewhere {
			return false
		}
		s.Failures[key]++
		if cause == claude.CauseUnknown && s.Failures[key] < maxUnknownFailures {
			return true
		}
		delete(s.Sessions, key)
		delete(s.Failures, key)
		s.Lost[key] = true
		continues, dropped = false, true
		return true
	})
	if dropped {
		a.log.Warn("dropped a conversation that cannot continue", "where", key)
	}
	return continues
}

func brokeBeforeActing(err error) bool {
	f, _ := errors.AsType[claude.RunError](err)
	return f.Cause == claude.CauseConversation && !f.Acted
}

func (a *Assistant) forgetLost(where talk.Place) {
	key := where.Key()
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
