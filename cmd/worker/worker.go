package worker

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

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const (
	Command      = "worker"
	configFlag   = "config"
	stateDirFlag = "state-dir"
	selfFlag     = "self"
	checkFlag    = "check"
	debugFlag    = "debug"
)

type Options struct {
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

func (o *Options) Bind(flags flagSet) {
	flags.StringVar(&o.Config, configFlag, "", "設定ファイルの `PATH`")
	flags.StringVar(&o.StateDir, stateDirFlag, "", "daemon が使っている state_dir の `PATH`")
	flags.StringVar(&o.Self, selfFlag, "", "本体に案内する assie の `PATH`")
	flags.BoolVar(&o.Check, checkFlag, false, "起動の合図を待つ前に、Discord につながるかを確かめる")
	flags.BoolVar(&o.Debug, debugFlag, false, "詳しいログを出す")
}

func (o *Options) Args() []string {
	args := []string{"--" + configFlag, o.Config, "--" + stateDirFlag, o.StateDir, "--" + selfFlag, o.Self}
	if o.Check {
		args = append(args, "--"+checkFlag)
	}
	if o.Debug {
		args = append(args, "--"+debugFlag)
	}
	return args
}

type Gateway interface {
	assistant.Chat
	approval.Asker
	StandBy(ctx context.Context) error
	Start(ctx context.Context, inbox assistant.Inbox, owner assistant.OwnerActions) error
	CatchUp(ctx context.Context)
	ServeFetch(ctx context.Context, l *socket.Listener) error
	ChannelName(channelID string) string
	Close() error
}

type Adapters struct {
	Connect         func(cfg config.Discord, token string, log *slog.Logger) (Gateway, error)
	Runner          func(bin string) ai.Runner
	Machine         assistant.Machine
	ServePermission func(ctx context.Context, l *socket.Listener, asker approval.Asker, log *slog.Logger) error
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
			return RejectDuplicate(dir)
		}
		time.Sleep(lockEvery)
	}
}

func RejectDuplicate(stateDir string) error {
	return fmt.Errorf("daemon はすでに動いています（state_dir: %s）。入れ替えるなら assie deploy を使うか、動いている daemon を止めてから起動してください", stateDir)
}

func Run(ctx context.Context, opts Options, adapters Adapters, log *slog.Logger) error {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	failures := &health.FailureLog{}
	log = slog.New(slog.NewMultiHandler(log.Handler(), failures))
	link, ctx := handover.Connect(ctx, os.Stdin, os.Stdout)
	go func() {
		<-link.Orphaned()
		if pid := os.Getpid(); syscall.Getpgrp() == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	cfg, token, err := prepare(opts)
	if err == nil {
		err = serve(ctx, cfg, token, opts, adapters, link, log, failures)
	}
	if err != nil {
		if failErr := link.Fail(err, errors.Is(err, store.ErrUnreadable)); failErr != nil {
			log.Warn("report the failure", "err", failErr)
		}
	}
	return err
}

func prepare(opts Options) (cfg *config.Config, token string, err error) {
	if err = config.LoadEnvFile(filepath.Join(filepath.Dir(opts.Config), "env")); err != nil {
		return nil, "", err
	}
	if cfg, err = config.Load(opts.Config); err != nil {
		return nil, "", err
	}
	if cfg.StateDir != opts.StateDir {
		return nil, "", fmt.Errorf("state_dir が %s から %s に変わっています。daemon を再起動してください", opts.StateDir, cfg.StateDir)
	}
	if token, err = config.TakeDiscordToken(cfg.Discord.TokenEnv); err != nil {
		return nil, "", err
	}
	if _, _, err = config.TakeServiceToken(); err != nil {
		return nil, "", err
	}
	if err = os.Setenv(config.StateDirEnv, cfg.StateDir); err != nil {
		return nil, "", fmt.Errorf("set %s: %w", config.StateDirEnv, err)
	}
	return cfg, token, nil
}

func serve(ctx context.Context, cfg *config.Config, token string, opts Options, adapters Adapters, link *handover.Link, log *slog.Logger, failures *health.FailureLog) error {
	if _, err := store.Open(cfg.StateDir); err != nil {
		return err
	}
	bot, err := adapters.Connect(cfg.Discord, token, log)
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
	a := assistant.New(cfg, st, adapters.Runner(cfg.Claude.Bin), adapters.Machine, bot, opts.Self, log)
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
			return adapters.ServePermission(ctx, ln, a.AskFromTurns(bot), log)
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

func leaveWhenAsked(ctx context.Context, link *handover.Link, a *assistant.Assistant, bot Gateway, stop func(), log *slog.Logger) {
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
