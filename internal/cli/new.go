// Package cli 提供 rapidgo CLI 的各子命令实现。
package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rapidgo/rapidgo/internal/scaffold"
)

const (
	frameworkModule  = "github.com/rapidgo/rapidgo"
	defaultFramework = "github.com/rapidgo/rapidgo"
)

// NewNewCmd 创建 `rapidgo new` 命令：从嵌入模板生成完整工程。
func NewNewCmd() *cobra.Command {
	var (
		modulePath string
		framework  string
	)
	cmd := &cobra.Command{
		Use:   "new <项目名>",
		Short: "创建新项目（含 REST/gRPC/cron/WebSocket/IM/MQ 完整装配）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := validateName(name); err != nil {
				return err
			}
			if modulePath == "" {
				modulePath = name
			}

			// --framework 指向本地框架源码目录时，生成相对 replace 便于本地联调
			rel := ""
			if framework != "" && isLocalPath(framework) {
				abs, err := filepath.Abs(framework)
				if err != nil {
					return err
				}
				if st, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil || st.IsDir() {
					return fmt.Errorf("--framework %s 不是包含 go.mod 的目录", framework)
				}
				targetAbs, err := filepath.Abs(name)
				if err != nil {
					return err
				}
				rel, err = filepath.Rel(targetAbs, abs)
				if err != nil {
					return err
				}
				rel = "./" + rel
			}

			data := scaffold.ProjectData{
				Name:         name,
				Module:       modulePath,
				Framework:    defaultFramework,
				FrameworkRel: rel,
				GoVersion:    goVersion(),
			}
			if err := scaffold.CreateProject(name, data); err != nil {
				return err
			}
			fmt.Printf("✅ 项目已创建: %s\n", name)
			fmt.Println(`
下一步：
  cd ` + name + `
  go mod tidy
  go run ./cmd/server

  REST API    http://127.0.0.1:8080/api/v1/users
  探活        http://127.0.0.1:8080/healthz
  IM 聊天演示  http://127.0.0.1:8080/chat.html`)
			return nil
		},
	}
	cmd.Flags().StringVar(&modulePath, "module", "", "go module 路径（默认为项目名）")
	cmd.Flags().StringVar(&framework, "framework", "", "本地框架源码目录（生成 replace 指令便于联调，如 --framework ../rapidgo）")
	return cmd
}

func validateName(name string) error {
	if name == "" || strings.ContainsAny(name, "/\\ ") {
		return fmt.Errorf("项目名 %q 不合法（不能含路径分隔符或空格）", name)
	}
	if _, err := os.Stat(name); err == nil {
		return fmt.Errorf("目录 %s 已存在", name)
	}
	return nil
}

func isLocalPath(p string) bool {
	return strings.HasPrefix(p, ".") || strings.HasPrefix(p, "/") || filepath.IsAbs(p)
}

func goVersion() string {
	v := runtime.Version() // go1.27.1
	if strings.HasPrefix(v, "go") {
		parts := strings.SplitN(v[2:], ".", 3)
		if len(parts) >= 2 {
			return parts[0] + "." + parts[1]
		}
	}
	return "1.22"
}
