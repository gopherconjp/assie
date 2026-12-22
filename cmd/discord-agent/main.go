// Command discord-agent は Discord を見張り、オーナーの DM にボードを出す常駐エージェント。
//
//	discord-agent [-config PATH] [-debug]          常駐する
//	discord-agent fetch [-limit N] <リンク|チャンネル ID>  発言を読む（本体が使う。読み取りだけ）
//	discord-agent permission-mcp -socket PATH      権限の確認の MCP サーバー（claude が起動する）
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

// configEnv は常駐プロセスが自分の設定ファイルを子プロセス（本体が動かす fetch）に伝える環境変数。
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

func loadConfig(path string) (*config.Config, string, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, "", err
	}
	token := os.Getenv(cfg.Discord.TokenEnv)
	if token == "" {
		return nil, "", fmt.Errorf("環境変数 %s に Discord の bot トークンを入れてください", cfg.Discord.TokenEnv)
	}
	return cfg, token, nil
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
	cfg, token, err := loadConfig(*path)
	if err != nil {
		return err
	}
	return discordbot.Fetch(cfg.Discord, token, fs.Arg(0), *limit, os.Stdout)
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

	cfg, token, err := loadConfig(*path)
	if err != nil {
		return err
	}
	// 本体が動かす fetch が同じ設定を読むように伝える。
	if abs, err := filepath.Abs(*path); err == nil {
		_ = os.Setenv(configEnv, abs)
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
	if *cfg.Claude.AskPermission {
		go func() {
			if err := permission.Listen(ctx, cfg.PermissionSocket(), bot, log); err != nil {
				log.Error("permission socket", "err", err)
			}
		}()
	}
	log.Info("discord-agent started", "state", cfg.StateDir)
	// Run は ctx が終わると、動いている作業（会話・実行・ルーティン）を待って戻る。その間も結果を DM で送れるよう、切るのはそのあと。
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
