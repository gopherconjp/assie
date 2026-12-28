package cmd

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/cmd/daemon"
	"github.com/gopherconjp/assie/cmd/watch"
	"github.com/gopherconjp/assie/cmd/worker"
	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/discord"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/config"
)

func daemonCommand() *cobra.Command {
	var path string
	var debug bool
	cmd := &cobra.Command{
		Use:   "daemon [--config PATH] [--debug]",
		Short: "常駐して Discord を見張る",
		Long:  "設定ファイルと同じディレクトリの env から bot トークンを読む。仕事は子プロセスがし、deploy で入れ替えられる。version のほかのコマンドは、動いている daemon に尋ねる。",
		Args:  rejectArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return daemon.Run(cmd.Context(), path, newLogger(debug)) },
	}
	cmd.Flags().StringVar(&path, "config", defaultConfigPath(), "設定ファイルの `PATH`")
	cmd.Flags().BoolVar(&debug, "debug", false, "詳しいログを出す")
	return cmd
}

func watchCommand() *cobra.Command {
	var path string
	var debug bool
	cmd := &cobra.Command{
		Use:   "watch [--config PATH] [--debug]",
		Short: "常駐プロセスを見張り、止まったら 1 回だけ再起動して DM で知らせる",
		Long:  "daemon とは別に launchd で動かす。1 分ごとに尋ね、Mac が起きているのに 5 分続けて応答がなければ、launchd に登録し直す。watch.url があれば、様子を見る画面に状態を送る。\ndaemon をわざと止めるときは、先に watch を止める。",
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return watch.Run(cmd.Context(), path, newMessenger, newLogger(debug))
		},
	}
	cmd.Flags().StringVar(&path, "config", defaultConfigPath(), "設定ファイルの `PATH`")
	cmd.Flags().BoolVar(&debug, "debug", false, "詳しいログを出す")
	return cmd
}

func newMessenger(ownerID, token string) (watch.Messenger, error) {
	return discord.NewMessenger(ownerID, token)
}

func deployCommand() *cobra.Command {
	return queryCommand(query.Deploy, query.Deploy, "常駐プロセスをブルーグリーンデプロイで更新する。新しい版を今の版と並べて準備し、作業が空いたら切り替え、失敗したら前の版に戻す",
		"入れ直した実行ファイルを使う。ダウンロードやビルドはしない。実行ファイルを入れ直すか、設定ファイルを直したあとに打つ。受け付けたらすぐ終わる。新しい版の準備ができ、動いている作業と待っている依頼がなくなったら切り替わる。待つ間も、今の版が依頼を受ける。準備や起動に失敗したら、今の版を使い続ける。\n進み具合は status の deploy に出る。state は preparing（準備中）、waiting（作業の終わりを待っている）、failed（失敗。理由は error）。切り替わると version と started_at が変わり、deploy は消える。待つ間に打ち直した入れ替えが失敗していたときは、先に準備できていた版に切り替わり、failed が残る。")
}

func statusCommand() *cobra.Command {
	return queryCommand(query.Status, query.Status, "常駐プロセスの版・起動時刻と、今効いている設定を JSON で出す（読み取りだけ）",
		"入れ替えを受け持つ親プロセスの版（supervisor_version）、本体のモデル（agent_model）と permission_mode、それを DM で設定ファイルの値から切り替えているか（agent_model_switched・permission_mode_switched）、確認なしで使える道具（allowed_tools）、内省役に渡す材料の名前（context_commands）、見張る対象（watch。channels が空なら読めるもの全部）。\nsupervisor_version が version と違うか空なら、親は古い版のまま動いている（空は、版を伝えない古い親）。親は deploy では新しくならない。親を直した版にするときだけ、deploy が消えてから launchd から再起動する。")
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "この実行ファイルの版を出す（常駐プロセスには尋ねない）",
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), assistant.Version()); err != nil {
				return fmt.Errorf("版を書き出せません: %w", err)
			}
			return nil
		},
	}
}

func workerCommand() *cobra.Command {
	var opts worker.Options
	cmd := &cobra.Command{
		Use:   worker.Command + " --config PATH --state-dir PATH --self PATH [--check] [--debug]",
		Short: "常駐の仕事をする子プロセス（daemon が起動する）",
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return worker.Run(cmd.Context(), opts, newWorkerAdapters(), newLogger(opts.Debug))
		},
	}
	opts.Bind(cmd.Flags())
	return cmd
}

func newWorkerAdapters() worker.Adapters {
	return worker.Adapters{
		Connect: func(cfg config.Discord, token string, log *slog.Logger) (worker.Gateway, error) {
			return discord.New(cfg, token, log)
		},
		Runner:          func(bin string) ai.Runner { return claude.CLI{Bin: bin} },
		Machine:         claude.Machine{},
		ServePermission: permission.Serve,
	}
}

func newLogger(debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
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
