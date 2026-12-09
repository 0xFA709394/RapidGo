package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rapidgo/rapidgo/internal/scaffold"
)

// NewGenCmd 创建 `rapidgo gen` 命令组。
func NewGenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gen",
		Short: "代码生成",
	}
	cmd.AddCommand(newGenCrudCmd(), newGenModuleCmd(), newGenMigrationCmd(), newGenProtoCmd())
	return cmd
}

func newGenCrudCmd() *cobra.Command {
	var (
		fields    string
		table     string
		module    string
		framework string
	)
	cmd := &cobra.Command{
		Use:   "crud <实体名>",
		Short: "生成实体的 model + handler，并写入路由注册（在项目根目录执行）",
		Example: `  rapidgo gen crud Order --fields "title:string,amount:float,remark:text"
  rapidgo gen crud User --fields "name:string,age:int" --table users`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if name == "" {
				return fmt.Errorf("实体名不能为空")
			}
			fieldSpecs, err := scaffold.ParseFields(fields)
			if err != nil {
				return err
			}
			if module == "" {
				module, err = readModulePath("go.mod")
				if err != nil {
					return fmt.Errorf("读取 go.mod 失败（请在项目根目录执行，或用 --module 指定）: %w", err)
				}
			}
			if framework == "" {
				framework = defaultFramework
			}
			if table == "" {
				table = strings.ToLower(name) + "s"
			}

			data := scaffold.CrudData{
				Name:      strings.ToUpper(name[:1]) + name[1:],
				NameLower: strings.ToLower(name[:1]) + name[1:],
				Table:     table,
				Module:    module,
				Framework: framework,
				Fields:    fieldSpecs,
			}
			files, registration, err := scaffold.RenderCrud(data)
			if err != nil {
				return err
			}
			for rel, content := range files {
				if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(rel, content, 0o644); err != nil {
					return err
				}
				fmt.Println("已生成:", rel)
			}

			// 自动插入路由注册
			routerFile := filepath.Join("internal", "router", "router.go")
			if updated, changed, err := scaffold.InsertRouterRegistration(routerFile, registration); err != nil {
				fmt.Fprintf(os.Stderr, "⚠️ 未能自动注册路由（%v），请手动在 api 分组下添加:\n%s\n", err, registration)
			} else if changed {
				if err := os.WriteFile(routerFile, []byte(updated), 0o644); err != nil {
					return err
				}
				fmt.Println("已更新:", routerFile)
			}

			// 自动登记 AutoMigrate（启动时自动建表）
			mainFile := filepath.Join("cmd", "server", "main.go")
			if updated, changed, err := scaffold.InsertAutoMigrate(mainFile, data.Name); err != nil {
				fmt.Fprintf(os.Stderr, "⚠️ 未能自动登记 AutoMigrate（%v），请手动在 cmd/server/main.go 的 db.AutoMigrate 中添加 &model.%s{}\n", err, data.Name)
			} else if changed {
				if err := os.WriteFile(mainFile, []byte(updated), 0o644); err != nil {
					return err
				}
				fmt.Println("已更新:", mainFile)
			}

			fmt.Printf(`
完成。模型 %s 已生成；如需扩展业务逻辑，将处理逻辑从 handler 下沉到 internal/service。
`, data.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&fields, "fields", "", "字段列表，格式 name:type（类型: string|text|int|int64|float|bool|time）")
	cmd.Flags().StringVar(&table, "table", "", "表名（默认实体名小写加 s）")
	cmd.Flags().StringVar(&module, "module", "", "go module 路径（默认读 go.mod）")
	cmd.Flags().StringVar(&framework, "framework", defaultFramework, "框架 import 路径")
	_ = cmd.MarkFlagRequired("fields")
	return cmd
}

func newGenModuleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "module <模块名>",
		Short: "生成业务模块骨架目录（model/handler 空文件）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.ToLower(args[0])
			dirs := []string{
				filepath.Join("internal", "service"),
				filepath.Join("internal", "repo"),
			}
			for _, d := range dirs {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return err
				}
			}
			fmt.Printf("✅ 模块 %s 的 service/repo 目录已就绪；实体代码用 rapidgo gen crud 生成。\n", name)
			return nil
		},
	}
}

func newGenMigrationCmd() *cobra.Command {
	var version uint64
	cmd := &cobra.Command{
		Use:   "migration <名称>",
		Short: "生成版本化数据库迁移及集中注册文件",
		Example: `  rapidgo gen migration add_users
  rapidgo gen migration add_order_status --version 20261209103000`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if version == 0 {
				parsed, err := strconv.ParseUint(time.Now().UTC().Format("20060102150405000"), 10, 64)
				if err != nil {
					return err
				}
				version = parsed
			}
			path, migration, registry, err := scaffold.RenderMigration(scaffold.MigrationData{
				Version: version, Name: args[0], Framework: defaultFramework,
			})
			if err != nil {
				return err
			}
			module, err := readModulePath("go.mod")
			if err != nil {
				return fmt.Errorf("生成 migrate 命令需要项目 go.mod: %w", err)
			}
			migrateCmd, err := scaffold.RenderMigrateCommand(module, defaultFramework)
			if err != nil {
				return err
			}
			matches, err := filepath.Glob(filepath.Join("internal", "database", fmt.Sprintf("%d_*.go", version)))
			if err != nil {
				return err
			}
			if len(matches) > 0 {
				return fmt.Errorf("迁移版本 %d 已存在: %s", version, matches[0])
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			registryPath := filepath.Join("internal", "database", "migrations.go")
			if _, err := os.Stat(registryPath); os.IsNotExist(err) {
				if err := writeExclusive(registryPath, registry); err != nil {
					return err
				}
				fmt.Println("已生成:", registryPath)
			} else if err != nil {
				return err
			}
			commandPath := filepath.Join("cmd", "migrate", "main.go")
			if err := os.MkdirAll(filepath.Dir(commandPath), 0o755); err != nil {
				return err
			}
			if _, err := os.Stat(commandPath); os.IsNotExist(err) {
				if err := writeExclusive(commandPath, migrateCmd); err != nil {
					return err
				}
				fmt.Println("已生成:", commandPath)
			} else if err != nil {
				return err
			}
			if err := writeExclusive(path, migration); err != nil {
				return err
			}
			fmt.Println("已生成:", path)
			fmt.Println("执行迁移: go run ./cmd/migrate -action=up；查看状态: go run ./cmd/migrate -action=status")
			return nil
		},
	}
	cmd.Flags().Uint64Var(&version, "version", 0, "迁移版本号（默认 UTC 毫秒时间戳）")
	return cmd
}

// newGenProtoCmd 生成 gRPC 代码：工具链齐备时实际执行 protoc。
func newGenProtoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "proto <file.proto>",
		Short: "生成 gRPC 代码到 internal/pb（需已安装 protoc 与插件）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(args[0]); err != nil {
				return fmt.Errorf("proto 文件不存在: %s", args[0])
			}
			missing := []string{}
			for _, tool := range []string{"protoc", "protoc-gen-go", "protoc-gen-go-grpc"} {
				if _, err := lookPath(tool); err != nil {
					missing = append(missing, tool)
				}
			}
			if len(missing) > 0 {
				fmt.Printf("缺少工具: %s\n\n安装：\n", strings.Join(missing, ", "))
				fmt.Println("  macOS:  brew install protoc && go install google.golang.org/protobuf/cmd/protoc-gen-go@latest && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest")
				return fmt.Errorf("工具链不完整")
			}

			module, err := readModulePath("go.mod")
			if err != nil {
				return err
			}
			outDir := "internal/pb"
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return err
			}

			cmdArgs := []string{
				"--go_out=" + outDir, "--go_opt=paths=source_relative",
				"--go-grpc_out=" + outDir, "--go-grpc_opt=paths=source_relative",
			}
			// proto 未声明 go_package 时用 module 路径补齐
			if !protoHasGoPackage(args[0]) {
				cmdArgs = append(cmdArgs, "--go_package="+module+"/"+outDir)
			}
			cmdArgs = append(cmdArgs, args[0])

			c := exec.Command("protoc", cmdArgs...)
			c.Stdout, c.Stderr = os.Stdout, os.Stderr
			if err := c.Run(); err != nil {
				return fmt.Errorf("protoc 执行失败: %w", err)
			}
			fmt.Println("✅ 已生成:", outDir)
			return nil
		},
	}
	return cmd
}

// protoHasGoPackage 检查 proto 文件是否已声明 go_package。
func protoHasGoPackage(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "go_package")
}

// ---- 工具函数 ----

func writeExclusive(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("生成文件 %s: %w", path, err)
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func readModulePath(goMod string) (string, error) {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("go.mod 中未找到 module 声明")
}

func filesKeys(m map[string][]byte, prefix string) string {
	for k := range m {
		if strings.Contains(k, prefix) {
			return k
		}
	}
	return ""
}

func lookPath(name string) (string, error) {
	return execLookPath(name)
}
