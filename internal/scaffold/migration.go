package scaffold

import (
	"fmt"
	"regexp"
	"strings"
)

// MigrationData 渲染一份版本化迁移及集中注册文件。
type MigrationData struct {
	Version   uint64
	Name      string
	Framework string
}

// RenderMigration 返回迁移相对路径、迁移内容和仅在首次需要创建的注册文件内容。
func RenderMigration(data MigrationData) (string, []byte, []byte, error) {
	if data.Version == 0 {
		return "", nil, nil, fmt.Errorf("migration version must be positive")
	}
	name := NormalizeMigrationName(data.Name)
	if name == "" {
		return "", nil, nil, fmt.Errorf("migration name required")
	}
	if data.Framework == "" {
		return "", nil, nil, fmt.Errorf("framework import path required")
	}
	data.Name = name
	migrationTemplate := mustTemplate("templates/migration/migration.go.tmpl")
	registryTemplate := mustTemplate("templates/migration/registry.go.tmpl")
	var migration, registry strings.Builder
	if err := migrationTemplate.Execute(&migration, data); err != nil {
		return "", nil, nil, err
	}
	if err := registryTemplate.Execute(&registry, data); err != nil {
		return "", nil, nil, err
	}
	path := fmt.Sprintf("internal/database/%d_%s.go", data.Version, data.Name)
	return path, []byte(migration.String()), []byte(registry.String()), nil
}

// RenderMigrateCommand 生成 go run ./cmd/migrate 所需的命令入口。
func RenderMigrateCommand(module, framework string) ([]byte, error) {
	if module == "" || framework == "" {
		return nil, fmt.Errorf("module and framework import paths required")
	}
	tmpl := mustTemplate("templates/migration/cmd.go.tmpl")
	var output strings.Builder
	if err := tmpl.Execute(&output, map[string]string{"Module": module, "Framework": framework}); err != nil {
		return nil, err
	}
	return []byte(output.String()), nil
}

var migrationNameRe = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// NormalizeMigrationName 将迁移说明转换为安全 snake_case 文件和版本名称。
func NormalizeMigrationName(name string) string {
	name = migrationNameRe.ReplaceAllString(strings.TrimSpace(name), "_")
	return strings.Trim(strings.ToLower(name), "_")
}
