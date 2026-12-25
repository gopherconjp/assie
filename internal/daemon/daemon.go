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

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

const WorkerCommand = "worker"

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

func newLogger(debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func alreadyRunning(stateDir string) error {
	return fmt.Errorf("daemon はすでに動いています（state_dir: %s）。入れ替えるなら assie deploy を使うか、動いている daemon を止めてから起動してください", stateDir)
}

func Run(ctx context.Context, path string, debug bool) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := store.LockUntilExit(cfg.StateDir, store.SupervisorLock); errors.Is(err, store.ErrLocked) {
		return alreadyRunning(cfg.StateDir)
	} else if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := []string{WorkerCommand, "--config", cfg.Path, "--state-dir", cfg.StateDir, "--self", self}
	if debug {
		args = append(args, "--debug")
	}
	s := supervisor.Supervisor{
		Source:  self,
		Dir:     filepath.Join(cfg.StateDir, "worker"),
		State:   filepath.Join(cfg.StateDir, store.FileName),
		Version: agent.Version(),
		Command: func(bin string, deploy bool) *exec.Cmd {
			cmd := exec.Command(bin, args...)
			if deploy {
				cmd.Args = append(cmd.Args, "--check")
			}
			cmd.Stderr = os.Stderr
			return cmd
		},
		Log:    newLogger(debug),
		Limits: supervisor.DefaultLimits,
	}
	if err := s.Run(ctx); err != nil {
		return fmt.Errorf("常駐の子プロセスが終わりました: %w", err)
	}
	return nil
}
