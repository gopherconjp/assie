package assistant

import (
	"context"
	"errors"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
)

const membersInChannel = "チャンネルの会話と、終わった作業からは、運営メンバーを見られません（返事をほかの人も読むため）"

func (a *Assistant) IsMember(userID string) bool { return a.settings.roster.IsMember(userID) }

func (a *Assistant) DecideMember(untilStop context.Context, messageID, key string, accept bool) error {
	return a.settings.roster.Decide(untilStop, messageID, key, accept)
}

func (s *settings) listMembers(ctx context.Context, _ *turn, _ struct{}) (string, error) {
	return s.roster.List(ctx)
}

func (s *settings) findPeople(ctx context.Context, _ *turn, args query.FindArgs) (string, error) {
	return s.roster.FindPeople(ctx, args.Name)
}

func (s *settings) proposeAdding(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return s.proposeMember(ctx, t, args.UserID, false)
}

func (s *settings) proposeRemoving(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return s.proposeMember(ctx, t, args.UserID, true)
}

func (s *settings) proposeMember(ctx context.Context, t *turn, userID string, remove bool) (string, error) {
	if talking, _ := t.now(); talking != inDM {
		return "", errors.New("運営メンバーを変える提案を出せるのは、オーナーとの DM の会話中だけです")
	}
	return s.roster.Propose(ctx, userID, remove)
}
