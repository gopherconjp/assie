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

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	WorkerCommand = "worker"
	configFlag    = "config"
	stateDirFlag  = "state-dir"
	selfFlag      = "self"
	checkFlag     = "check"
	debugFlag     = "debug"
)

func Run(ctx context.Context, path string, debug bool) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err = store.LockUntilExit(cfg.StateDir, store.SupervisorLock); errors.Is(err, store.ErrLocked) {
		return rejectDuplicate(cfg.StateDir)
	} else if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := []string{WorkerCommand, "--" + configFlag, cfg.Path, "--" + stateDirFlag, cfg.StateDir, "--" + selfFlag, self}
	if debug {
		args = append(args, "--"+debugFlag)
	}
	s := handover.Runner{
		Source:  self,
		Dir:     filepath.Join(cfg.StateDir, "worker"),
		State:   filepath.Join(cfg.StateDir, store.FileName),
		Version: assistant.Version(),
		Command: func(bin string, deploy bool) *exec.Cmd {
			cmd := exec.CommandContext(context.WithoutCancel(ctx), bin, args...)
			if deploy {
				cmd.Args = append(cmd.Args, "--"+checkFlag)
			}
			cmd.Stderr = os.Stderr
			return cmd
		},
		Log:    newLogger(debug),
		Limits: handover.DefaultLimits,
	}
	if err := s.Run(ctx); err != nil {
		return fmt.Errorf("常駐の子プロセスが終わりました: %w", err)
	}
	return nil
}

func rejectDuplicate(stateDir string) error {
	return fmt.Errorf("daemon はすでに動いています（state_dir: %s）。入れ替えるなら assie deploy を使うか、動いている daemon を止めてから起動してください", stateDir)
}

func newLogger(debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}
