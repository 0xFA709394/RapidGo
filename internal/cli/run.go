package cli

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/rapidgo/rapidgo"
)

func execLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// NewRunCmd 创建 `rapidgo run` 命令。
func NewRunCmd() *Command {
	return &Command{
		Use:   "run",
		Short: "启动服务（等价于 go run ./cmd/server）",
		RunE: func(cmd *Command, args []string) error {
			if _, err := os.Stat("cmd/server"); err != nil {
				return fmt.Errorf("未找到 cmd/server（请在项目根目录执行）")
			}
			c := exec.Command("go", "run", "./cmd/server")
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			c.Stdin = os.Stdin
			return c.Run()
		},
	}
}

// NewVersionCmd 创建 `rapidgo version` 命令。
func NewVersionCmd() *Command {
	return &Command{
		Use:   "version",
		Short: "显示版本",
		Run: func(cmd *Command, args []string) {
			fmt.Println("rapidgo " + rapidgo.Version)
		},
	}
}
