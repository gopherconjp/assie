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

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/socket"
	"github.com/gopherconjp/assie/internal/store"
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	bot, err := discordbot.New(cfg.Discord, token, log)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	a := agent.New(cfg, st, claude.CLI{Bin: cfg.Claude.Bin}, bot, self, log)
	if err := a.Recover(); err != nil {
		return fmt.Errorf("前回の途中で止まった作業を復旧できませんでした: %w", err)
	}
	endpoints := []endpoint{
		{"fetch", cfg.FetchSocket(), bot.ServeFetch},
		{"query", cfg.QuerySocket(), a.ServeQueries},
	}
	if cfg.Claude.AsksPermission() {
		endpoints = append(endpoints, endpoint{"permission", cfg.PermissionSocket(), func(ctx context.Context, ln *socket.Listener) error {
			return permission.Serve(ctx, ln, bot, log)
		}})
	}
	socks, err := openSockets(ctx, endpoints)
	if err != nil {
		return err
	}
	if err := bot.Start(ctx, a, a); err != nil {
		return errors.Join(err, socks.close())
	}
	socks.serve(cancel)
	log.Info("assie started", "state", cfg.StateDir)
	a.Run(ctx)
	err = socks.close()
	if err := bot.Close(); err != nil {
		log.Warn("discord close", "err", err)
	}
	return errors.Join(err, st.Flush())
}

func defaultConfigPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "assie", "config.yaml")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "assie", "config.yaml")
	}
	return "config.yaml"
}
