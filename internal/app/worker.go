package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/discord"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

type WorkerOptions struct {
	Config   string
	StateDir string
	Self     string
	Check    bool
	Debug    bool
}

type flagSet interface {
	StringVar(p *string, name, value, usage string)
	BoolVar(p *bool, name string, value bool, usage string)
}

func (o *WorkerOptions) Bind(flags flagSet) {
	flags.StringVar(&o.Config, configFlag, "", "設定ファイルの `PATH`")
	flags.StringVar(&o.StateDir, stateDirFlag, "", "daemon が使っている state_dir の `PATH`")
	flags.StringVar(&o.Self, selfFlag, "", "本体に案内する assie の `PATH`")
	flags.BoolVar(&o.Check, checkFlag, false, "起動の合図を待つ前に、Discord につながるかを確かめる")
	flags.BoolVar(&o.Debug, debugFlag, false, "詳しいログを出す")
}

type gateway interface {
	assistant.Chat
	approval.Asker
	StandBy(ctx context.Context) error
	Start(ctx context.Context, inbox discord.Inbox, owner discord.OwnerActions) error
	CatchUp(ctx context.Context)
	ServeFetch(ctx context.Context, l *socket.Listener) error
	ChannelName(channelID string) string
	Close() error
}

type newGateway func(cfg config.Discord, token string, log *slog.Logger) (gateway, error)

func newBot(cfg config.Discord, token string, log *slog.Logger) (gateway, error) {
	return discord.New(cfg, token, log)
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
			return rejectDuplicate(dir)
		}
		time.Sleep(lockEvery)
	}
}

func RunWorker(ctx context.Context, opts WorkerOptions) error {
	return runWorker(ctx, opts, newBot)
}

func runWorker(ctx context.Context, opts WorkerOptions, connect newGateway) error {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	failures := &health.FailureLog{}
	log := slog.New(slog.NewMultiHandler(newLogger(opts.Debug).Handler(), failures))
	link, ctx := handover.Connect(ctx, os.Stdin, os.Stdout)
	go func() {
		<-link.Orphaned()
		if pid := os.Getpid(); syscall.Getpgrp() == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	cfg, token, err := prepare(opts)
	if err == nil {
		err = serve(ctx, cfg, opts, func() (gateway, error) { return connect(cfg.Discord, token, log) }, link, log, failures)
	}
	if err != nil {
		if failErr := link.Fail(err, errors.Is(err, store.ErrUnreadable)); failErr != nil {
			log.Warn("report the failure", "err", failErr)
		}
	}
	return err
}

func prepare(opts WorkerOptions) (cfg *config.Config, token string, err error) {
	if err = config.LoadEnvFile(filepath.Join(filepath.Dir(opts.Config), "env")); err != nil {
		return nil, "", err
	}
	if cfg, err = config.Load(opts.Config); err != nil {
		return nil, "", err
	}
	if cfg.StateDir != opts.StateDir {
		return nil, "", fmt.Errorf("state_dir が %s から %s に変わっています。daemon を再起動してください", opts.StateDir, cfg.StateDir)
	}
	if token, err = takeToken(cfg.Discord.TokenEnv); err != nil {
		return nil, "", err
	}
	if _, err = takeServiceToken(); err != nil {
		return nil, "", err
	}
	if err = os.Setenv(config.StateDirEnv, cfg.StateDir); err != nil {
		return nil, "", fmt.Errorf("set %s: %w", config.StateDirEnv, err)
	}
	return cfg, token, nil
}

func serve(ctx context.Context, cfg *config.Config, opts WorkerOptions, connect func() (gateway, error), link *handover.Link, log *slog.Logger, failures *health.FailureLog) error {
	if _, err := store.Open(cfg.StateDir); err != nil {
		return err
	}
	bot, err := connect()
	if err != nil {
		return err
	}
	closeBot := sync.OnceFunc(func() {
		if closeErr := bot.Close(); closeErr != nil {
			log.Warn("discord close", "err", closeErr)
		}
	})
	defer closeBot()
	if opts.Check {
		if err = bot.StandBy(ctx); err != nil {
			return err
		}
	}
	start, err := link.WaitStart(ctx, assistant.Version())
	if err != nil || !start {
		return err
	}
	if err = lockState(ctx, cfg.StateDir); err != nil {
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
	a := assistant.New(cfg, st, claude.CLI{Bin: cfg.Claude.Bin}, claude.Machine{}, bot, opts.Self, log)
	a.RunUnder(link, copied)
	a.ShowHealth(assistant.HealthSources{Failures: failures.Failures, ChannelName: bot.ChannelName})
	if err = a.Recover(ctx); err != nil {
		return fmt.Errorf("前回の途中で止まった作業を復旧できませんでした: %w", err)
	}
	endpoints := []endpoint{
		{"fetch", cfg.FetchSocket(), bot.ServeFetch},
		{"query", cfg.QuerySocket(), a.ServeQueries},
	}
	if cfg.Claude.AsksPermission() {
		endpoints = append(endpoints, endpoint{"permission", cfg.PermissionSocket(), func(ctx context.Context, ln *socket.Listener) error {
			return permission.Serve(ctx, ln, a.AskFromTurns(bot), log)
		}})
	}
	socks, err := openSockets(ctx, endpoints)
	if err != nil {
		return err
	}
	if err = bot.Start(ctx, a, a); err != nil {
		return errors.Join(err, socks.close())
	}
	socks.serve(cancel)
	log.Info("assie started", "state", cfg.StateDir)
	if err = link.ReportServing(); err != nil {
		log.Warn("report the start", "err", err)
	}
	go leaveWhenAsked(ctx, link, a, bot, cancel, log)
	a.Run(ctx)
	err = socks.close()
	closeBot()
	return errors.Join(err, st.Flush())
}

func leaveWhenAsked(ctx context.Context, link *handover.Link, a *assistant.Assistant, bot gateway, stop func(), log *slog.Logger) {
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
				if err := link.ReportLeaving(); err != nil {
					log.Warn("report leaving", "err", err)
				}
				stop()
			})
		}
	}
}
