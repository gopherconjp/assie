package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/discordbot"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func takeToken(name string) (string, error) {
	token := os.Getenv(name)
	if token == "" {
		return "", fmt.Errorf("環境変数 %s に Discord の bot トークンを入れてください", name)
	}
	if err := os.Unsetenv(name); err != nil {
		return "", fmt.Errorf("unset %s: %w", name, err)
	}
	return token, nil
}

func runDaemon(ctx context.Context, path string, debug bool) error {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	if err := config.LoadEnvFile(filepath.Join(filepath.Dir(path), "env")); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := store.LockUntilExit(cfg.StateDir); errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("daemon はすでに動いています（state_dir: %s）。入れ替えるなら、動いている daemon を止めてから起動してください", cfg.StateDir)
	} else if err != nil {
		return err
	}
	token, err := takeToken(cfg.Discord.TokenEnv)
	if err != nil {
		return err
	}
	if err := os.Setenv(config.StateDirEnv, cfg.StateDir); err != nil {
		return fmt.Errorf("set %s: %w", config.StateDirEnv, err)
	}
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	bot, err := discordbot.New(cfg.Discord, token, log)
	if err != nil {
		return err
	}
	a := agent.New(cfg, st, claude.CLI{Bin: cfg.Claude.Bin}, bot, log)
	if err := bot.Start(ctx, a); err != nil {
		return err
	}
	go func() {
		if err := bot.ServeFetch(ctx, cfg.FetchSocket()); err != nil {
			log.Error("fetch socket", "err", err)
		}
	}()
	go func() {
		if err := a.ServeQueries(ctx, cfg.QuerySocket()); err != nil {
			log.Error("query socket", "err", err)
		}
	}()
	if cfg.Claude.AsksPermission() {
		go func() {
			if err := permission.Listen(ctx, cfg.PermissionSocket(), bot, log); err != nil {
				log.Error("permission socket", "err", err)
			}
		}()
	}
	log.Info("discord-agent started", "state", cfg.StateDir)
	a.Run(ctx)
	if err := bot.Close(); err != nil {
		log.Warn("discord close", "err", err)
	}
	return nil
}

func defaultConfigPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "discord-agent", "config.yaml")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "discord-agent", "config.yaml")
	}
	return "config.yaml"
}
