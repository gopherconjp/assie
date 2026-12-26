package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/config"
)

func routinesCommand() *cobra.Command {
	cmd := queryCommand(assistant.QueryRoutines, assistant.QueryRoutines, "登録済みのルーティンを JSON で出す（読み取りだけ）",
		"設定ファイル（config.yaml）と routines.yaml の両方。名前、時刻（every か、at と days か、after_gap）、前回の実行時刻（last。なければまだ動いていない）、登録先（source）。\n今動いているルーティンの last は、今回の時刻になる。同じ名前でも、時刻の指定が違えば別のルーティン。読めない routines.yaml、書き方に誤りのある定義、名前も時刻の指定も重なる定義（後に書いた方）は動かない。その理由が skipped に出る。")
	cmd.AddCommand(
		queryCommand("file", assistant.QueryRoutineItems, "routines.yaml の版と、番号を付けた項目を prompt も含めて出す（読み取りだけ。チャンネルの会話では使えない）",
			"その版と番号を渡して、add・change・remove で直す。"),
		addRoutineCommand(),
		changeRoutineCommand(),
		removeRoutineCommand(),
	)
	return cmd
}

const (
	routineUsage   = "[--name TEXT] [--every 4h | --at HH:MM --days 1,5 | --after-gap 30m] [--prompt TEXT]"
	editingRoutine = "読んだあとに routines.yaml が変わっていたら書かずに断るので、読み直してやり直す。チャンネルの会話では使えない。"
	routineRules   = "after_gap は、常駐プロセスがその長さより長く止まっていたら（マシンの電源断とスリープを含む）、起動か復帰の数分後に 1 回動かす。書き方に誤りのある項目と、名前も時刻の指定も重なる項目は書かない。書けたら新しい版を返す。\n" + editingRoutine
	pointedRoutine = "許可を尋ねる DM で何を直すかが分かるように、その項目の今の名前も渡す。番号と名前が合わなければ断る。config.yaml のルーティンは直せない。\n"
)

func addRoutineCommand() *cobra.Command {
	var routine assistant.AddRoutineArgs
	cmd := &cobra.Command{
		Use:   "add --version <版> " + routineUsage,
		Short: "routines.yaml にルーティンを足す",
		Long:  "name と prompt と、every・at・after_gap のどれか 1 つが要る。" + routineRules,
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkRoutineFields(cmd); err != nil {
				return err
			}
			if err := checkRoutineVersion(cmd, routine.Version); err != nil {
				return err
			}
			return ask(cmd, assistant.QueryAddRoutine, routine)
		},
	}
	bindVersionFlag(cmd, &routine.Version)
	bindRoutineFlags(cmd, &routine.Routine)
	return cmd
}

func changeRoutineCommand() *cobra.Command {
	var routine assistant.ChangeRoutineArgs
	cmd := &cobra.Command{
		Use:   "change <番号> --version <版> --current '<今の名前>' " + routineUsage,
		Short: "routines.yaml の項目を、渡した所だけ変える",
		Long:  pointedRoutine + "every か after_gap を渡すと、ほかの時刻の指定と days が消える。at を渡すと every と after_gap が消える。" + routineRules,
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := routineNumber(cmd, args)
			if err != nil {
				return err
			}
			if err := checkRoutineFields(cmd); err != nil {
				return err
			}
			if err := checkRoutineVersion(cmd, routine.Version); err != nil {
				return err
			}
			routine.Number = number
			return ask(cmd, assistant.QueryChangeRoutine, routine)
		},
	}
	bindVersionFlag(cmd, &routine.Version)
	bindCurrentFlag(cmd, &routine.Current)
	bindRoutineFlags(cmd, &routine.Routine)
	return cmd
}

func removeRoutineCommand() *cobra.Command {
	var routine assistant.RemoveRoutineArgs
	cmd := &cobra.Command{
		Use:   "remove <番号> --version <版> --current '<今の名前>'",
		Short: "routines.yaml の項目を消す",
		Long:  pointedRoutine + "消したあとは番号が変わるので、続けて直すなら読み直す。" + editingRoutine,
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := routineNumber(cmd, args)
			if err != nil {
				return err
			}
			if err := checkRoutineVersion(cmd, routine.Version); err != nil {
				return err
			}
			routine.Number = number
			return ask(cmd, assistant.QueryRemoveRoutine, routine)
		},
	}
	bindVersionFlag(cmd, &routine.Version)
	bindCurrentFlag(cmd, &routine.Current)
	return cmd
}

func bindVersionFlag(cmd *cobra.Command, version *string) {
	cmd.Flags().StringVar(version, "version", "", "routines file で読んだ `版`")
}

func bindCurrentFlag(cmd *cobra.Command, current *string) {
	cmd.Flags().StringVar(current, "current", "", "番号で指す項目の `今の名前`（名前がなければ空）")
}

func bindRoutineFlags(cmd *cobra.Command, r *config.Routine) {
	cmd.Flags().StringVar(&r.Name, "name", "", "名前 `TEXT`")
	cmd.Flags().DurationVar(&r.Every, "every", 0, "動かす間隔 `4h`（5m 以上）")
	cmd.Flags().DurationVar(&r.AfterGap, "after-gap", 0, "これより長く止まっていたら、動き出したあとに 1 回動かす `30m`（5m 以上）")
	cmd.Flags().StringVar(&r.At, "at", "", "動かす時刻 `HH:MM`")
	cmd.Flags().IntSliceVar(&r.Days, "days", nil, "at の曜日 `0〜6`（0 が日曜。カンマで区切る。毎日なら 0,1,2,3,4,5,6）")
	cmd.Flags().StringVar(&r.Prompt, "prompt", "", "本体に届ける指示 `TEXT`（一重引用符で囲む）")
}

func routineNumber(cmd *cobra.Command, args []string) (int, error) {
	if len(args) != 1 {
		return 0, errors.New("項目の番号を 1 つ渡してください" + hint(cmd))
	}
	ids, err := parseIDs(cmd, "項目", args)
	if err != nil {
		return 0, err
	}
	if !cmd.Flags().Changed("current") {
		return 0, errors.New("項目の今の名前を --current に渡してください" + hint(cmd))
	}
	return ids[0], nil
}

func checkRoutineFields(cmd *cobra.Command) error {
	var empty []string
	for _, name := range []string{"name", "every", "after-gap", "at", "days", "prompt"} {
		f := cmd.Flags().Lookup(name)
		if !f.Changed {
			continue
		}
		if v := f.Value.String(); v == "" || v == "0s" {
			empty = append(empty, "--"+name)
		}
	}
	if len(empty) > 0 {
		return fmt.Errorf("空の値は渡せません: %s%s", strings.Join(empty, " "), hint(cmd))
	}
	return nil
}

func checkRoutineVersion(cmd *cobra.Command, version string) error {
	if version == "" {
		return errors.New("routines file で読んだ版を --version に渡してください" + hint(cmd))
	}
	return nil
}
