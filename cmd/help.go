package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func helpCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "help [コマンド]",
		Short:  "使い方を出す",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			target, rest, err := cmd.Root().Find(args)
			if err != nil {
				return fmt.Errorf("コマンドを探せません: %w", err)
			}
			if len(rest) > 0 {
				return rejectUnknownCommand(rest)
			}
			return target.Help()
		},
	}
}

func hint(cmd *cobra.Command) string {
	return fmt.Sprintf("（使い方: %s --help）", cmd.CommandPath())
}

func helpText(cmd *cobra.Command) string {
	var b strings.Builder
	if cmd.HasParent() {
		fmt.Fprintf(&b, "%s\n\n使い方:\n  %s\n", strings.TrimSpace(cmd.Short+"\n"+cmd.Long), usage(cmd))
		if flags := cmd.LocalNonPersistentFlags(); flags.HasAvailableFlags() {
			fmt.Fprintf(&b, "\nフラグ:\n%s", flags.FlagUsages())
		}
		if cmd.HasAvailableSubCommands() {
			b.WriteString("\nコマンド:\n")
			writeCommands(&b, cmd, "")
		}
		return strings.TrimSpace(b.String())
	}
	fmt.Fprintf(&b, "%s\n\n使い方:\n  %[2]s <コマンド> [引数]\n  %[2]s <コマンド> --help（コマンドごとの説明）\n", cmd.Short, cliName)
	for _, g := range cmd.Groups() {
		fmt.Fprintf(&b, "\n%s\n", g.Title)
		writeCommands(&b, cmd, g.ID)
	}
	return strings.TrimSpace(b.String())
}

func usage(cmd *cobra.Command) string {
	return cmd.Parent().CommandPath() + " " + cmd.Use
}

func writeCommands(b *strings.Builder, parent *cobra.Command, group string) {
	for _, c := range parent.Commands() {
		if !c.IsAvailableCommand() || c.GroupID != group {
			continue
		}
		fmt.Fprintf(b, "  %s\n      %s\n", usage(c), c.Short)
		writeCommands(b, c, "")
	}
}
