package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/discordbot"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func main() {
	c, args, err := resolve(os.Args[1:])
	if err == nil {
		err = c.run(args)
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
	fs := newFlags("fetch")
	path := fs.String("socket", config.ClientFetchSocket(), "常駐プロセスの fetch の socket")
	limit := fs.Int("limit", 30, "読む件数（100 まで）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("発言のリンクかチャンネル ID を 1 つ渡してください（使い方: discord-agent fetch --help）")
	}
	return discordbot.Fetch(context.Background(), *path, fs.Arg(0), *limit, os.Stdout)
}

func runQuery(name string) func([]string) error {
	return func(args []string) error {
		fs := newFlags(name)
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("余分な引数です: %q", fs.Args())
		}
		return agent.Ask(context.Background(), config.ClientQuerySocket(), agent.Query{Name: name}, os.Stdout)
	}
}

func runClose(args []string) error {
	fs := newFlags(agent.QueryClose)
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := strconv.Atoi(strings.TrimPrefix(fs.Arg(0), "#"))
	reason := strings.TrimSpace(strings.Join(fs.Args()[min(1, fs.NArg()):], " "))
	if err != nil || reason == "" {
		return errors.New("項目の番号と、何をして済んだかを渡してください（使い方: discord-agent close --help）")
	}
	return agent.Ask(context.Background(), config.ClientQuerySocket(), agent.Query{Name: agent.QueryClose, ItemID: id, Reason: reason}, os.Stdout)
}

func runPermissionMCP(args []string) error {
	fs := newFlags("permission-mcp")
	socket := fs.String("socket", "", "常駐プロセスの権限の確認の socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return permission.ServeMCP(context.Background(), os.Stdin, os.Stdout, *socket)
}

func runDaemon(args []string) error { return daemon(args, false) }

func runLegacyDaemon(args []string) error { return daemon(args, true) }

func daemon(args []string, legacy bool) error {
	fs := newFlags("daemon")
	path := fs.String("config", defaultConfigPath(), "設定ファイル")
	debug := fs.Bool("debug", false, "詳しいログを出す")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("余分な引数です: %q", fs.Args())
	}

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if legacy {
		log.Warn("コマンドなしの起動は今後やめる予定です。launchd の plist などの起動を `discord-agent daemon` に変えてください")
	}

	if err := config.LoadEnvFile(filepath.Join(filepath.Dir(*path), "env")); err != nil {
		return err
	}
	cfg, err := config.Load(*path)
	if err != nil {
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
	go func() {
		if err := a.ServeQueries(ctx, cfg.QuerySocket()); err != nil {
			log.Error("query socket", "err", err)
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
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "discord-agent", "config.yaml")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "discord-agent", "config.yaml")
	}
	return "config.yaml"
}
