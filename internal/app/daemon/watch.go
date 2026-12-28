package daemon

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

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

type Messenger interface {
	Send(ctx context.Context, text string) error
}

type NewMessenger func(ownerID, token string) (Messenger, error)

func Watch(ctx context.Context, path string, debug bool, connect NewMessenger) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	env := os.Environ()
	err = runWatch(ctx, path, debug, connect)
	if !errors.Is(err, health.ErrReplaced) {
		return err
	}
	newLogger(debug).Info("the daemon has been replaced, starting over as the installed version")
	if err := syscall.Exec(self, os.Args, env); err != nil {
		return fmt.Errorf("入れ直した assie で見張りを始められません: %w", err)
	}
	return nil
}

func runWatch(ctx context.Context, path string, debug bool, connect NewMessenger) error {
	if err := config.LoadEnvFile(filepath.Join(filepath.Dir(path), "env")); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err = store.LockUntilExit(cfg.StateDir, store.WatchLock); errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("watch はすでに動いています（state_dir: %s）", cfg.StateDir)
	} else if err != nil {
		return err
	}
	token, err := takeToken(cfg.Discord.TokenEnv)
	if err != nil {
		return err
	}
	owner, err := connect(cfg.Discord.OwnerID, token)
	if err != nil {
		return err
	}
	service, err := takeServiceToken()
	if err != nil {
		return err
	}
	w := health.Watcher{
		Path:     filepath.Join(cfg.StateDir, health.RecordName),
		Probe:    func(ctx context.Context) (*health.Health, error) { return askHealth(ctx, cfg.QuerySocket()) },
		Restart:  health.Launchd{Label: cfg.Watch.Label, Plist: cfg.Watch.Plist}.Restart,
		Swapping: func() bool { return handover.Swapping(filepath.Join(cfg.StateDir, store.FileName)) },
		Notify:   owner.Send,
		Log:      newLogger(debug),
	}
	if cfg.Watch.URL != "" {
		page := health.Page{URL: cfg.Watch.URL, ServiceToken: service}
		if service.ID == "" || service.Secret == "" {
			return fmt.Errorf("watch.url に送るには、環境変数 %s と %s に Cloudflare Access のサービストークンを入れてください", config.WatchClientIDEnv, config.WatchClientSecretEnv)
		}
		w.Publish = page.Publish
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return w.Run(ctx)
}

func askHealth(ctx context.Context, path string) (*health.Health, error) {
	var out bytes.Buffer
	err := query.Send(ctx, path, query.Query{Name: query.Health}, &out)
	if _, refused := errors.AsType[socket.RefusalError](err); refused {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseHealth(out.Bytes()), nil
}

func parseHealth(reply []byte) *health.Health {
	var h health.Health
	if json.Unmarshal(reply, &h) != nil {
		return nil
	}
	return &h
}
