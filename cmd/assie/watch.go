package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/socket"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
	"github.com/gopherconjp/assie/internal/watch"
)

func watchCommand() *cobra.Command {
	var path string
	var debug bool
	cmd := &cobra.Command{
		Use:   "watch [--config PATH] [--debug]",
		Short: "常駐プロセスを見張り、止まったら 1 回だけ再起動して DM で知らせる",
		Long:  "daemon とは別に launchd で動かす。1 分ごとに尋ね、Mac が起きているのに 5 分続けて応答がなければ、launchd に登録し直す。watch.url があれば、様子を見る画面に状態を送る。\ndaemon をわざと止めるときは、先に watch を止める。",
		Args:  noArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return watchAndFollow(cmd.Context(), path, debug) },
	}
	cmd.Flags().StringVar(&path, "config", defaultConfigPath(), "設定ファイルの `PATH`")
	cmd.Flags().BoolVar(&debug, "debug", false, "詳しいログを出す")
	return cmd
}

func watchAndFollow(ctx context.Context, path string, debug bool) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	env := os.Environ()
	err = runWatch(ctx, path, debug)
	if !errors.Is(err, watch.ErrReplaced) {
		return err
	}
	newLogger(debug).Info("the daemon has been replaced, starting over as the installed version")
	if err := syscall.Exec(self, os.Args, env); err != nil {
		return fmt.Errorf("入れ直した assie で見張りを始められません: %w", err)
	}
	return nil
}

func runWatch(ctx context.Context, path string, debug bool) error {
	if err := config.LoadEnvFile(filepath.Join(filepath.Dir(path), "env")); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := store.LockUntilExit(cfg.StateDir, store.WatchLock); errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("watch はすでに動いています（state_dir: %s）", cfg.StateDir)
	} else if err != nil {
		return err
	}
	token, err := takeToken(cfg.Discord.TokenEnv)
	if err != nil {
		return err
	}
	owner, err := discordbot.NewMessenger(cfg.Discord.OwnerID, token)
	if err != nil {
		return err
	}
	service, err := takeServiceToken()
	if err != nil {
		return err
	}
	w := watch.Watcher{
		Path:     filepath.Join(cfg.StateDir, "watch.json"),
		Probe:    func(ctx context.Context) (*watch.Health, error) { return askHealth(ctx, cfg.QuerySocket()) },
		Restart:  watch.Launchd{Label: cfg.Watch.Label, Plist: cfg.Watch.Plist}.Restart,
		Swapping: func() bool { return supervisor.Swapping(filepath.Join(cfg.StateDir, store.FileName)) },
		Notify:   owner.Send,
		Log:      newLogger(debug),
	}
	if cfg.Watch.URL != "" {
		page := watch.Page{URL: cfg.Watch.URL, ServiceToken: service}
		if service.ID == "" || service.Secret == "" {
			return fmt.Errorf("watch.url に送るには、環境変数 %s と %s に Cloudflare Access のサービストークンを入れてください", config.WatchClientIDEnv, config.WatchClientSecretEnv)
		}
		w.Publish = page.Publish
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return w.Run(ctx)
}

func takeServiceToken() (watch.ServiceToken, error) {
	token := watch.ServiceToken{ID: os.Getenv(config.WatchClientIDEnv), Secret: os.Getenv(config.WatchClientSecretEnv)}
	if err := errors.Join(os.Unsetenv(config.WatchClientIDEnv), os.Unsetenv(config.WatchClientSecretEnv)); err != nil {
		return watch.ServiceToken{}, fmt.Errorf("unset the service token: %w", err)
	}
	return token, nil
}

func askHealth(ctx context.Context, path string) (*watch.Health, error) {
	q, err := agent.NewQuery(agent.QueryHealth, nil)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = agent.Ask(ctx, path, q, &out)
	if _, refused := errors.AsType[socket.Refusal](err); refused {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h watch.Health
	if err := json.Unmarshal(out.Bytes(), &h); err != nil {
		return nil, nil
	}
	return &h, nil
}
