package cmd

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/config"
)

func queryCommand(name, query, short, long string) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: short,
		Long:  long,
		Args:  rejectArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return ask(cmd, query, nil) },
	}
}

func ask(cmd *cobra.Command, name string, args any) error {
	q, err := assistant.NewQuery(name, args)
	if err != nil {
		return err
	}
	q.Turn = os.Getenv(assistant.TurnEnv)
	return assistant.Ask(cmd.Context(), config.ForClient().QuerySocket(), q, cmd.OutOrStdout())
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
	id, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
	if err != nil {
		return 0, fmt.Errorf("item ID: %w", err)
	}
	return id, nil
}
