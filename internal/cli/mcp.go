package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/mcp"
	"github.com/gopherconjp/assie/internal/permission"
)

func permissionMCPCommand() *cobra.Command {
	var socket, from string
	cmd := &cobra.Command{
		Use:   permission.MCPCommand + " --socket PATH --from TEXT",
		Short: "道具の許可をオーナーに尋ねる MCP サーバー（daemon が起動した claude が使う）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return permission.ServeMCP(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), socket, from)
		},
	}
	cmd.Flags().StringVar(&socket, permission.SocketFlag, "", "常駐プロセスの権限の確認の socket の `PATH`")
	cmd.Flags().StringVar(&from, permission.FromFlag, "", "許可を尋ねる DM に出す、どの作業からかの `TEXT`")
	return cmd
}

func guestMCPCommand() *cobra.Command {
	return turnMCPCommand(agent.GuestMCPCommand, agent.GuestMCPServer, "一覧にない人の依頼に、発言の読み取りと質問だけを渡す MCP サーバー（daemon が起動した claude が使う）", guestTools)
}

func dmMCPCommand() *cobra.Command {
	return turnMCPCommand(agent.DMMCPCommand, agent.DMMCPServer, "作業の途中で届いたオーナーの DM に返事を送る MCP サーバー（daemon が起動した claude が使う）", dmTools)
}

func turnMCPCommand(name, server, short string, tools func(turn string, paths config.Paths) []mcp.Tool) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: short,
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			turn := os.Getenv(agent.TurnEnv)
			if turn == "" {
				return errors.New(agent.TurnEnv + " がないので、どの依頼からか分かりません")
			}
			return mcp.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), server, tools(turn, config.ForClient())...)
		},
	}
}
