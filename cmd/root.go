package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

const cliName = "assie"

func Run() int {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func init() {
	cobra.EnableCommandSorting = false
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:               cliName,
		Short:             "Discord を見張り、オーナーがやること・決めることを DM のボードに集める。",
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return rejectUnknownCommand(args)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return errors.New(helpText(cmd)) },
	}
	root.PersistentFlags().BoolP("help", "h", false, "使い方を出す")
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) { _, _ = fmt.Fprintln(cmd.OutOrStdout(), helpText(cmd)) })
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return fmt.Errorf("フラグを読めません: %w%s", err, hint(cmd))
	})
	root.SetHelpCommand(helpCommand())
	addGroup(root, "human", "人が使う:",
		daemonCommand(),
		watchCommand(),
		deployCommand(),
		statusCommand(),
		versionCommand(),
	)
	addGroup(root, "agent", "本体が使う:",
		boardCommand(),
		askCommand(),
		routinesCommand(),
		notesCommand(),
		membersCommand(),
		errorsCommand(),
		fetchCommand(),
	)
	addGroup(root, "internal", "内部用:",
		permissionMCPCommand(),
		guestMCPCommand(),
		dmMCPCommand(),
		workerCommand(),
	)
	return root
}

func addGroup(root *cobra.Command, id, title string, commands ...*cobra.Command) {
	root.AddGroup(&cobra.Group{ID: id, Title: title})
	for _, c := range commands {
		c.GroupID = id
	}
	root.AddCommand(commands...)
}

func rejectArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("余分な引数です: %q%s", args, hint(cmd))
	}
	return nil
}

func rejectUnknownCommand(args []string) error {
	return fmt.Errorf("知らないコマンドです: %q（一覧: %s --help）", args[0], cliName)
}
