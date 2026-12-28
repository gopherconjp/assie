package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/gopherconjp/assie/cmd/worker"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
)

func Run(ctx context.Context, path string, log *slog.Logger) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err = store.LockUntilExit(cfg.StateDir, store.SupervisorLock); errors.Is(err, store.ErrLocked) {
		return worker.RejectDuplicate(cfg.StateDir)
	} else if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := handover.Runner{
		Source:  self,
		Dir:     filepath.Join(cfg.StateDir, "worker"),
		State:   filepath.Join(cfg.StateDir, store.FileName),
		Version: assistant.Version(),
		Command: func(bin string, deploy bool) *exec.Cmd {
			opts := worker.Options{Config: cfg.Path, StateDir: cfg.StateDir, Self: self, Check: deploy, Debug: log.Enabled(ctx, slog.LevelDebug)}
			cmd := exec.CommandContext(context.WithoutCancel(ctx), bin, append([]string{worker.Command}, opts.Args()...)...)
			cmd.Stderr = os.Stderr
			return cmd
		},
		Log:    log,
		Limits: handover.DefaultLimits,
	}
	if err := s.Run(ctx); err != nil {
		return fmt.Errorf("常駐の子プロセスが終わりました: %w", err)
	}
	return nil
}
