package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/socket"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
	"github.com/gopherconjp/assie/internal/watch"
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

func runDaemon(ctx context.Context, path string, debug bool) error {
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
	args := []string{workerCommandName, "--config", cfg.Path, "--state-dir", cfg.StateDir, "--self", self}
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

type workerOptions struct {
	config   string
	stateDir string
	self     string
	check    bool
	debug    bool
}

const (
	lockWait  = 10 * time.Second
	lockEvery = 100 * time.Millisecond
)

func lockState(ctx context.Context, dir string) error {
	deadline := time.Now().Add(lockWait)
	for {
		err := store.LockUntilExit(dir, store.DaemonLock)
		if !errors.Is(err, store.ErrLocked) {
			return err
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return alreadyRunning(dir)
		}
		time.Sleep(lockEvery)
	}
}

func runWorker(ctx context.Context, opts workerOptions) error {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	failures := watch.NewFailureLog(newLogger(opts.debug).Handler())
	log := slog.New(failures)
	link, ctx := supervisor.Connect(ctx, os.Stdin, os.Stdout)
	go func() {
		<-link.Orphaned()
		if pid := os.Getpid(); syscall.Getpgrp() == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	err := serve(ctx, opts, link, log, failures)
	if err != nil {
		if err := link.Fail(err, errors.Is(err, store.ErrUnreadable)); err != nil {
			log.Warn("report the failure", "err", err)
		}
	}
	return err
}

func serve(ctx context.Context, opts workerOptions, link *supervisor.Link, log *slog.Logger, failures *watch.FailureLog) error {
	path := opts.config
	if err := config.LoadEnvFile(filepath.Join(filepath.Dir(path), "env")); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if cfg.StateDir != opts.stateDir {
		return fmt.Errorf("state_dir が %s から %s に変わっています。daemon を再起動してください", opts.stateDir, cfg.StateDir)
	}
	token, err := takeToken(cfg.Discord.TokenEnv)
	if err != nil {
		return err
	}
	if _, err := takeServiceToken(); err != nil {
		return err
	}
	if err := os.Setenv(config.StateDirEnv, cfg.StateDir); err != nil {
		return fmt.Errorf("set %s: %w", config.StateDirEnv, err)
	}
	if _, err := store.Open(cfg.StateDir); err != nil {
		return err
	}
	bot, err := discordbot.New(cfg.Discord, token, log)
	if err != nil {
		return err
	}
	closeBot := sync.OnceFunc(func() {
		if err := bot.Close(); err != nil {
			log.Warn("discord close", "err", err)
		}
	})
	defer closeBot()
	if opts.check {
		if err := bot.Standby(ctx); err != nil {
			return err
		}
	}
	if start, err := link.WaitStart(ctx, agent.Version()); err != nil || !start {
		return err
	}
	if err := lockState(ctx, cfg.StateDir); err != nil {
		return err
	}
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	copied, err := os.Executable()
	if err != nil {
		return fmt.Errorf("assie の実行ファイルのパスが分かりません: %w", err)
	}
	a := agent.New(cfg, st, claude.CLI{Bin: cfg.Claude.Bin}, bot, opts.self, log)
	a.RunUnder(link, copied)
	a.ShowHealth(agent.HealthSources{Failures: failures.Failures, Permissions: bot.WaitingPermissions})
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
	if err := link.Serving(); err != nil {
		log.Warn("report the start", "err", err)
	}
	go leaveWhenAsked(ctx, link, a, bot, cancel, log)
	a.Run(ctx)
	err = socks.close()
	closeBot()
	return errors.Join(err, st.Flush())
}

func leaveWhenAsked(ctx context.Context, link *supervisor.Link, a *agent.Agent, bot *discordbot.Bot, stop func(), log *slog.Logger) {
	for {
		select {
		case <-ctx.Done():
			return
		case leave := <-link.LeaveAsked():
			if !leave {
				a.Stay()
				bot.CatchUp(ctx)
				continue
			}
			a.LeaveWhenIdle(func() {
				if err := link.Leaving(); err != nil {
					log.Warn("report leaving", "err", err)
				}
				stop()
			})
		}
	}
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
