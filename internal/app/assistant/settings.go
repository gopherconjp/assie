package assistant

import (
	"context"

	"github.com/gopherconjp/assie/internal/app/assistant/member"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
)

type settings struct {
	setting.Settings

	roster member.Roster
}

func (a *Assistant) Pick(untilStop context.Context, messageID, key string, n int) error {
	return a.settings.Pick(untilStop, messageID, key, n)
}
