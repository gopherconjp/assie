// Command discord-agent は Discord を見張り、オーナーの DM にボードを出す常駐エージェント。
package main

import (
	"context"
	"flag"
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
	"github.com/gopherconjp/discord-agent/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	path := flag.String("config", defaultConfigPath(), "設定ファイル")
	debug := flag.Bool("debug", false, "詳しいログを出す")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	token := os.Getenv(cfg.Discord.TokenEnv)
	if token == "" {
		return fmt.Errorf("環境変数 %s に Discord の bot トークンを入れてください", cfg.Discord.TokenEnv)
	}
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	bot, err := discordbot.New(cfg.Discord, token, log)
	if err != nil {
		return err
	}
	a := agent.New(cfg, st, claude.CLI{Bin: cfg.Claude.Bin}, bot, log)
	if err := bot.Start(ctx, a); err != nil {
		return err
	}
	log.Info("discord-agent started", "state", cfg.StateDir)
	a.Run(ctx)
	// 先に切って、新しいボタンや DM を受けないようにしてから、動いている実行を待つ。
	if err := bot.Close(); err != nil {
		log.Warn("discord close", "err", err)
	}
	log.Info("shutting down; waiting for running tasks")
	a.Shutdown()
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
