package orm

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// SortFields 将 API 排序字段映射到安全数据库列名。
type SortFields map[string]string

// OrderBy 解析 "name,-created_at" 形式排序，仅允许白名单字段，最多 3 个排序键。
// 空表达式返回空条件；Repo.List 会额外按 id DESC 保证同值记录稳定排序。
func OrderBy(expression string, fields SortFields) (ListCondition, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return func(q *gorm.DB) *gorm.DB { return q }, nil
	}
	parts := strings.Split(expression, ",")
	if len(parts) > 3 {
		return nil, errorsx.New(errorsx.CodeValidation, "too many sort fields")
	}
	type order struct{ column, direction string }
	orders := make([]order, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, errorsx.New(errorsx.CodeValidation, "invalid sort expression")
		}
		direction := "ASC"
		name := part
		if strings.HasPrefix(part, "-") {
			direction = "DESC"
			name = strings.TrimPrefix(part, "-")
		}
		column, ok := fields[name]
		if !ok || !validDBColumn(column) {
			return nil, errorsx.New(errorsx.CodeValidation, "invalid sort field")
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		orders = append(orders, order{column: column, direction: direction})
	}
	return func(q *gorm.DB) *gorm.DB {
		for _, order := range orders {
			q = q.Order(order.column + " " + order.direction)
		}
		return q
	}, nil
}

// Filters 将 url.Values 中的精确匹配参数转换为 WHERE，仅允许白名单字段。
// 同名多值取第一个，字段顺序固定以保证生成 SQL 稳定。
func Filters(values url.Values, fields map[string]string) (ListCondition, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	type filter struct{ column, value string }
	filters := make([]filter, 0, len(keys))
	for _, key := range keys {
		column, ok := fields[key]
		if !ok || !validDBColumn(column) {
			return nil, errorsx.New(errorsx.CodeValidation, "invalid filter field")
		}
		items := values[key]
		if len(items) == 0 {
			continue
		}
		filters = append(filters, filter{column: column, value: items[0]})
	}
	return func(q *gorm.DB) *gorm.DB {
		for _, filter := range filters {
			q = q.Where(filter.column+" = ?", filter.value)
		}
		return q
	}, nil
}

// Search 对多个白名单列执行 OR LIKE 搜索，并转义用户值中的 LIKE 通配符。
// 空搜索值返回空条件；大小写行为由数据库和列 collation 决定。
func Search(columns []string, value string) (ListCondition, error) {
	if len(columns) == 0 {
		return nil, errorsx.New(errorsx.CodeValidation, "search columns required")
	}
	for _, column := range columns {
		if !validDBColumn(column) {
			return nil, errorsx.New(errorsx.CodeValidation, "invalid search column")
		}
	}
	if value == "" {
		return func(q *gorm.DB) *gorm.DB { return q }, nil
	}
	pattern := "%" + EscapeLike(value) + "%"
	conditions := make([]string, len(columns))
	args := make([]any, len(columns))
	for i, column := range columns {
		conditions[i] = fmt.Sprintf("%s LIKE ? ESCAPE '\\'", column)
		args[i] = pattern
	}
	return func(q *gorm.DB) *gorm.DB {
		return q.Where("("+strings.Join(conditions, " OR ")+")", args...)
	}, nil
}

// EscapeLike 转义 LIKE 特殊字符，使 %、_ 和反斜杠按字面值匹配。
func EscapeLike(value string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(value)
}

func validDBColumn(column string) bool {
	if column == "" {
		return false
	}
	for i, char := range column {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_' {
			continue
		}
		if i > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}
