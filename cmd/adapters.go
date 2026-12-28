package cmd

import (
	"log/slog"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/discord"
	"github.com/gopherconjp/assie/internal/app"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/config"
)

func newAdapters() app.Adapters {
	return app.Adapters{
		Connect: func(cfg config.Discord, token string, log *slog.Logger) (app.Gateway, error) {
			return discord.New(cfg, token, log)
		},
		Runner:          func(bin string) ai.Runner { return claude.CLI{Bin: bin} },
		Machine:         claude.Machine{},
		ServePermission: permission.Serve,
	}
}

func newMessenger(ownerID, token string) (app.Messenger, error) {
	return discord.NewMessenger(ownerID, token)
}
