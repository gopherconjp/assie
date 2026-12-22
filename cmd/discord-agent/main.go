package main

import (
	"context"
	"errors"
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
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

const configEnv = "DISCORD_AGENT_CONFIG"

func main() {
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "fetch":
		err = runFetch(os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "permission-mcp":
		err = runPermissionMCP(os.Args[2:])
	default:
		err = run(os.Args[1:])
	}
	if err != nil {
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

func runFetch(args []string) error {
	fs := flag.NewFlagSet("fetch", flag.ExitOnError)
	path := fs.String("config", defaultConfigPath(), "設定ファイル")
	limit := fs.Int("limit", 30, "読む件数（100 まで）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: discord-agent fetch [-limit N] <発言のリンク|チャンネル ID>")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	return discordbot.Fetch(context.Background(), cfg.FetchSocket(), fs.Arg(0), *limit, os.Stdout)
}

func runPermissionMCP(args []string) error {
	fs := flag.NewFlagSet("permission-mcp", flag.ExitOnError)
	socket := fs.String("socket", "", "常駐プロセスの権限の確認の socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return permission.ServeMCP(context.Background(), os.Stdin, os.Stdout, *socket)
}

func run(args []string) error {
	fs := flag.NewFlagSet("discord-agent", flag.ExitOnError)
	path := fs.String("config", defaultConfigPath(), "設定ファイル")
	debug := fs.Bool("debug", false, "詳しいログを出す")
	if err := fs.Parse(args); err != nil {
		return err
	}

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	token, err := takeToken(cfg.Discord.TokenEnv)
	if err != nil {
		return err
	}

	_ = os.Setenv(configEnv, cfg.Path)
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
	go func() {
		if err := bot.ServeFetch(ctx, cfg.FetchSocket()); err != nil {
			log.Error("fetch socket", "err", err)
		}
	}()
	if *cfg.Claude.AskPermission {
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
	if p := os.Getenv(configEnv); p != "" {
		return p
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "discord-agent", "config.yaml")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "discord-agent", "config.yaml")
	}
	return "config.yaml"
}
