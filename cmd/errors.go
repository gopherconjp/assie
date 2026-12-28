package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
)

func errorsCommand() *cobra.Command {
	cmd := queryCommand(query.Errors, query.Errors, "最近のエラーを、ID と状態を付けて JSON で出す（読み取りだけ）",
		"新しい順に 20 件まで。ID・時刻・種類（ログの見出し）・状態。常駐プロセスのエラーと、見張り（watch）が記録した「常駐プロセスの停止」。常駐プロセスを入れ替えても残る。原因はログで調べる。\n状態は unchecked（未確認）・investigating（調査中）・fixing（対応中）・resolved（解消済み）。チャンネルの会話では使えない。")
	cmd.AddCommand(markErrorsCommand())
	return cmd
}

func markErrorsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mark <状態> <ID>...",
		Short: "エラーの状態を変える。解消済みにしてよいのは、直ったのを現物で確かめたものだけ",
		Long:  "状態は次のどれか。\nunchecked: 未確認。まだ調べていない。\ninvestigating: 調査中。調べ始めたら付ける。\nfixing: 対応中。原因が分かって直している間。修正の反映待ちを含む。\nresolved: 解消済み。直ったのを現物で確かめたら付ける。\nID は errors で分かる。1 つでも知らない ID があれば、どれも変えない。同じ種類のエラーがまた起きたら、別のエラーとして未確認で並ぶ。様子を見る画面には、見張りが 1 分ごとに送る。チャンネルの会話では使えない。",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return errors.New("状態 1 つと、エラーの ID を渡してください" + hint(cmd))
			}
			return ask(cmd, query.MarkErrors, query.MarkErrorsArgs{Status: args[0], ErrorIDs: args[1:]})
		},
	}
}
