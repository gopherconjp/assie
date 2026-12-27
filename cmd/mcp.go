package cmd

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/adapter/claude/turntools"
	"github.com/gopherconjp/assie/internal/app/assistant"
)

func permissionMCPCommand() *cobra.Command {
	var socket, from, turn string
	cmd := &cobra.Command{
		Use:   permission.MCPCommand + " --socket PATH --from TEXT --turn KEY",
		Short: "道具の許可をオーナーか依頼した人に尋ねる MCP サーバー（daemon が起動した claude が使う）",
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return permission.ServeMCP(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), socket, from, turn)
		},
	}
	cmd.Flags().StringVar(&socket, permission.SocketFlag, "", "常駐プロセスの権限の確認の socket の `PATH`")
	cmd.Flags().StringVar(&from, permission.FromFlag, "", "許可を尋ねる DM に出す、どの作業からかの `TEXT`")
	cmd.Flags().StringVar(&turn, permission.TurnFlag, "", "だれに尋ねるかを常駐プロセスが決める、作業の `KEY`")
	return cmd
}

func guestMCPCommand() *cobra.Command {
	return turnMCPCommand(assistant.GuestMCPCommand, "一覧にない人の依頼に、発言の読み取りと質問だけを渡す MCP サーバー（daemon が起動した claude が使う）", turntools.ServeGuest)
}

func dmMCPCommand() *cobra.Command {
	return turnMCPCommand(assistant.DMMCPCommand, "作業の途中で届いたオーナーの DM に返事を送る MCP サーバー（daemon が起動した claude が使う）", turntools.ServeDM)
}

func turnMCPCommand(name, short string, serve func(context.Context, io.Reader, io.Writer) error) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: short,
		Args:  rejectArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}
