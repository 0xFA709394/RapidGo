package orm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

var migrationFilePattern = regexp.MustCompile(`^([0-9]+)[_-](.+)\.up\.sql$`)

// SQLMigration 创建一个执行 SQL 的迁移；upSQL/downSQL 支持多语句。
func SQLMigration(version uint64, name, upSQL, downSQL string) Migration {
	migration := Migration{
		Version: version,
		Name:    name,
		Up: func(ctx context.Context, tx *gorm.DB) error {
			return executeSQL(ctx, tx, upSQL)
		},
	}
	if strings.TrimSpace(downSQL) != "" {
		migration.Down = func(ctx context.Context, tx *gorm.DB) error {
			return executeSQL(ctx, tx, downSQL)
		}
	}
	return migration
}

// LoadMigrationsFS 从 fs.FS 的 dir 目录加载 `NNNN_name.up.sql` / `NNNN_name.down.sql`。
// Down 文件可选；同一版本重复或缺少对应 Up 会返回错误。
func LoadMigrationsFS(fsys fs.FS, dir string) ([]Migration, error) {
	if fsys == nil {
		return nil, errors.New("orm: migration filesystem required")
	}
	dir = strings.Trim(strings.TrimSpace(dir), "/")
	if dir == "" {
		dir = "."
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("orm: read migrations dir: %w", err)
	}
	type pair struct {
		version uint64
		name    string
		base    string
	}
	pairs := map[string]pair{}
	downs := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		filename := entry.Name()
		if strings.HasSuffix(filename, ".down.sql") {
			base := strings.TrimSuffix(filename, ".down.sql")
			downs[base] = filename
			continue
		}
		match := migrationFilePattern.FindStringSubmatch(filename)
		if match == nil {
			continue
		}
		version, err := strconv.ParseUint(match[1], 10, 64)
		if err != nil || version == 0 {
			return nil, fmt.Errorf("orm: invalid migration version in %s", filename)
		}
		name := match[2]
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("orm: empty migration name in %s", filename)
		}
		base := strings.TrimSuffix(filename, ".up.sql")
		if _, exists := pairs[base]; exists {
			return nil, fmt.Errorf("orm: duplicate migration file %s", filename)
		}
		pairs[base] = pair{version: version, name: name, base: base}
	}
	for base, filename := range downs {
		if _, ok := pairs[base]; !ok {
			return nil, fmt.Errorf("orm: down migration %s has no matching up file", filename)
		}
	}
	ordered := make([]pair, 0, len(pairs))
	seen := map[uint64]string{}
	for _, item := range pairs {
		if previous, ok := seen[item.version]; ok {
			return nil, fmt.Errorf("orm: duplicate migration version %d (%s and %s)", item.version, previous, item.base)
		}
		seen[item.version] = item.base
		ordered = append(ordered, item)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].version < ordered[j].version })

	migrations := make([]Migration, 0, len(ordered))
	for _, item := range ordered {
		upPath := path.Join(dir, item.base+".up.sql")
		upSQL, err := fs.ReadFile(fsys, upPath)
		if err != nil {
			return nil, fmt.Errorf("orm: read %s: %w", upPath, err)
		}
		var downSQL []byte
		if filename, ok := downs[item.base]; ok {
			downPath := path.Join(dir, filename)
			downSQL, err = fs.ReadFile(fsys, downPath)
			if err != nil {
				return nil, fmt.Errorf("orm: read %s: %w", downPath, err)
			}
		}
		migrations = append(migrations, SQLMigration(item.version, item.name, string(upSQL), string(downSQL)))
	}
	return migrations, nil
}

// LoadMigrationsDir 从本地目录加载 SQL 迁移文件。
func LoadMigrationsDir(dir string) ([]Migration, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("orm: migration dir required")
	}
	return LoadMigrationsFS(os.DirFS(dir), ".")
}

func executeSQL(ctx context.Context, tx *gorm.DB, source string) error {
	if tx == nil {
		return errors.New("orm: nil migration transaction")
	}
	for _, statement := range splitSQL(source) {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := tx.WithContext(ctx).Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

// splitSQL 按分号拆分 SQL，忽略字符串、标识符、注释和 PostgreSQL dollar quote 中的分号。
func splitSQL(source string) []string {
	var statements []string
	var current strings.Builder
	for i := 0; i < len(source); {
		char := source[i]
		switch {
		case char == '-' && i+1 < len(source) && source[i+1] == '-':
			i += 2
			for i < len(source) && source[i] != '\n' {
				i++
			}
		case char == '#' && atLineStart(source, i):
			i++
			for i < len(source) && source[i] != '\n' {
				i++
			}
		case char == '/' && i+1 < len(source) && source[i+1] == '*':
			i += 2
			for i+1 < len(source) && !(source[i] == '*' && source[i+1] == '/') {
				i++
			}
			if i+1 < len(source) {
				i += 2
			}
			current.WriteByte(' ')
		case char == '\'' || char == '"' || char == '`':
			quote := char
			current.WriteByte(char)
			i++
			for i < len(source) {
				current.WriteByte(source[i])
				if source[i] == '\\' && quote == '\'' && i+1 < len(source) {
					i++
					current.WriteByte(source[i])
					i++
					continue
				}
				if source[i] == quote {
					if i+1 < len(source) && source[i+1] == quote {
						i++
						current.WriteByte(source[i])
						i++
						continue
					}
					i++
					break
				}
				i++
			}
		case char == '$':
			tagEnd := i + 1
			for tagEnd < len(source) && source[tagEnd] != '$' && (isLetter(source[tagEnd]) || isDigit(source[tagEnd]) || source[tagEnd] == '_') {
				tagEnd++
			}
			if tagEnd < len(source) && source[tagEnd] == '$' {
				delimiter := source[i : tagEnd+1]
				closing := strings.Index(source[tagEnd+1:], delimiter)
				if closing >= 0 {
					end := tagEnd + 1 + closing + len(delimiter)
					current.WriteString(source[i:end])
					i = end
					continue
				}
			}
			current.WriteByte(char)
			i++
		case char == ';':
			statement := strings.TrimSpace(current.String())
			if statement != "" {
				statements = append(statements, statement)
			}
			current.Reset()
			i++
		default:
			current.WriteByte(char)
			i++
		}
	}
	if statement := strings.TrimSpace(current.String()); statement != "" {
		statements = append(statements, statement)
	}
	return statements
}

func atLineStart(source string, index int) bool {
	for i := index - 1; i >= 0; i-- {
		switch source[i] {
		case ' ', '\t', '\r':
			continue
		case '\n':
			return true
		default:
			return false
		}
	}
	return true
}

func isLetter(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
}

func isDigit(char byte) bool {
	return char >= '0' && char <= '9'
}
