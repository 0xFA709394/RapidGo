// rapidgo CLI：项目脚手架与代码生成。
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/rapidgo/rapidgo/internal/cli"
)

func main() {
	root := &cobra.Command{
		Use:   "rapidgo",
		Short: "RapidGo 快速开发框架脚手架",
		Long: `RapidGo 是一套支持多种服务类型（REST / gRPC / cron / WebSocket / IM / MQ）的
Go 快速开发框架。本 CLI 用于创建项目与生成业务代码。`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(cli.NewNewCmd(), cli.NewGenCmd(), cli.NewRunCmd(), cli.NewVersionCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}
