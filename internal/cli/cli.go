package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
)

const (
	cliName           = "assie"
	workerCommandName = "worker"
)

func Run() int {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func newRoot() *cobra.Command {
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:               cliName,
		Short:             "Discord を見張り、オーナーがやること・決めることを DM のボードに集める。",
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return unknownCommand(args)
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

func queryCommand(name, query, short, long string) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: short,
		Long:  long,
		Args:  noArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return ask(cmd, query, nil) },
	}
}

func ask(cmd *cobra.Command, name string, args any) error {
	q, err := agent.NewQuery(name, args)
	if err != nil {
		return err
	}
	q.Turn = os.Getenv(agent.TurnEnv)
	return agent.Ask(cmd.Context(), config.ForClient().QuerySocket(), q, cmd.OutOrStdout())
}

func parseIDs(cmd *cobra.Command, what string, args []string) ([]int, error) {
	ids := make([]int, len(args))
	for i, arg := range args {
		id, err := itemID(arg)
		if err != nil {
			return nil, fmt.Errorf("%sの番号を渡してください: %q%s", what, arg, hint(cmd))
		}
		ids[i] = id
	}
	return ids, nil
}

func itemID(arg string) (int, error) {
	return strconv.Atoi(strings.TrimPrefix(arg, "#"))
}

func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("余分な引数です: %q%s", args, hint(cmd))
	}
	return nil
}

func unknownCommand(args []string) error {
	return fmt.Errorf("知らないコマンドです: %q（一覧: %s --help）", args[0], cliName)
}
