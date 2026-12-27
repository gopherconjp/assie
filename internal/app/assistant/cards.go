package assistant

import (
	"log/slog"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type cards struct {
	st    *store.Store
	chat  Chat
	log   *slog.Logger
	now   func() time.Time
	board *config.Board
	notes *sharedfile.Notes

	syncing   sync.Mutex
	resending sync.Mutex
}
