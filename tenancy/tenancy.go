// Package tenancy 提供多租户上下文与 GORM 自动隔离插件：
// 注册租户表后，查询/更新/删除自动追加 tenant_id 条件，创建自动写入租户 ID；
// 未提供租户、或缺少租户字段时会直接报错，避免跨租户数据泄露。
package tenancy

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrTenantRequired 表示当前上下文没有租户，但操作了已注册的租户表。
	ErrTenantRequired = errors.New("tenancy: tenant required")
	// ErrMissingTenantField 表示模型没有找到租户列。
	ErrMissingTenantField = errors.New("tenancy: tenant column not found on model")
	// ErrInvalidPlugin 表示插件配置非法。
	ErrInvalidPlugin = errors.New("tenancy: invalid plugin config")
)

type tenantKey struct{}

type tenantValue struct {
	id     string
	system bool
}

// WithTenant 把租户 ID 写入 context。空 ID 会被视为未设置。
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenantValue{id: strings.TrimSpace(tenantID)})
}

// WithSystem 标记系统上下文，插件将跳过租户隔离；仅用于后台任务/运维脚本。
func WithSystem(ctx context.Context) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenantValue{system: true})
}

// TenantID 返回 context 中的租户 ID。
func TenantID(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	value, ok := ctx.Value(tenantKey{}).(tenantValue)
	if !ok || value.system || value.id == "" {
		return "", false
	}
	return value.id, true
}

// Require 返回租户 ID，未设置时返回 ErrTenantRequired。
func Require(ctx context.Context) (string, error) {
	if id, ok := TenantID(ctx); ok {
		return id, nil
	}
	return "", ErrTenantRequired
}

// IsSystem 判断是否处于系统上下文。
func IsSystem(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	value, ok := ctx.Value(tenantKey{}).(tenantValue)
	return ok && value.system
}

// Plugin 是 GORM 多租户自动隔离插件。
type Plugin struct {
	column string
	tables map[string]bool
}

var _ gorm.Plugin = (*Plugin)(nil)

var columnPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// NewPlugin 创建插件。column 为租户列名（如 tenant_id），tables 为需要隔离的表名。
func NewPlugin(column string, tables ...string) (*Plugin, error) {
	column = strings.TrimSpace(column)
	if !columnPattern.MatchString(column) {
		return nil, fmt.Errorf("%w: invalid tenant column %q", ErrInvalidPlugin, column)
	}
	if len(tables) == 0 {
		return nil, fmt.Errorf("%w: at least one table required", ErrInvalidPlugin)
	}
	set := make(map[string]bool, len(tables))
	for _, table := range tables {
		table = strings.TrimSpace(table)
		if table == "" {
			return nil, fmt.Errorf("%w: empty table name", ErrInvalidPlugin)
		}
		set[table] = true
	}
	return &Plugin{column: column, tables: set}, nil
}

// Name 实现 gorm.Plugin。
func (p *Plugin) Name() string { return "rapidgo:tenancy" }

// Initialize 注册 GORM 回调。
func (p *Plugin) Initialize(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("%w: nil db", ErrInvalidPlugin)
	}
	if err := db.Callback().Create().Before("gorm:create").Register("rapidgo:tenancy:create", p.beforeCreate); err != nil {
		return fmt.Errorf("tenancy: register create callback: %w", err)
	}
	if err := db.Callback().Query().Before("gorm:query").Register("rapidgo:tenancy:query", p.beforeQuery); err != nil {
		return fmt.Errorf("tenancy: register query callback: %w", err)
	}
	if err := db.Callback().Update().Before("gorm:update").Register("rapidgo:tenancy:update", p.beforeUpdate); err != nil {
		return fmt.Errorf("tenancy: register update callback: %w", err)
	}
	if err := db.Callback().Delete().Before("gorm:delete").Register("rapidgo:tenancy:delete", p.beforeDelete); err != nil {
		return fmt.Errorf("tenancy: register delete callback: %w", err)
	}
	return nil
}

func (p *Plugin) beforeCreate(db *gorm.DB) {
	tenantID, scoped, err := p.resolve(db.Statement)
	if err != nil {
		_ = db.AddError(err)
		return
	}
	if !scoped {
		return
	}
	if err := p.setTenant(db.Statement, tenantID); err != nil {
		_ = db.AddError(err)
	}
}

func (p *Plugin) beforeQuery(db *gorm.DB)  { p.applyWhere(db) }
func (p *Plugin) beforeDelete(db *gorm.DB) { p.applyWhere(db) }

func (p *Plugin) beforeUpdate(db *gorm.DB) {
	tenantID, scoped, err := p.resolve(db.Statement)
	if err != nil {
		_ = db.AddError(err)
		return
	}
	if !scoped {
		return
	}
	table := statementTable(db.Statement)
	db.Statement.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Eq{Column: clause.Column{Table: table, Name: p.column}, Value: tenantID},
	}})
	// 强制租户列保持不变，防止通过 Update("tenant_id", ...) 把记录搬到其他租户。
	db.Statement.SetColumn(p.column, tenantID, true)
}

func (p *Plugin) applyWhere(db *gorm.DB) {
	tenantID, scoped, err := p.resolve(db.Statement)
	if err != nil {
		_ = db.AddError(err)
		return
	}
	if !scoped {
		return
	}
	table := statementTable(db.Statement)
	db.Statement.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Eq{Column: clause.Column{Table: table, Name: p.column}, Value: tenantID},
	}})
}

// resolve 返回租户 ID 与是否应作用于当前表。未注册表返回 scoped=false。
func (p *Plugin) resolve(stmt *gorm.Statement) (string, bool, error) {
	if stmt == nil {
		return "", false, nil
	}
	table := statementTable(stmt)
	if !p.tables[table] {
		return "", false, nil
	}
	if IsSystem(stmt.Context) {
		return "", false, nil
	}
	id, ok := TenantID(stmt.Context)
	if !ok {
		return "", false, fmt.Errorf("%w: table %s", ErrTenantRequired, table)
	}
	return id, true, nil
}

func statementTable(stmt *gorm.Statement) string {
	if stmt == nil {
		return ""
	}
	if stmt.Schema != nil && stmt.Schema.Table != "" {
		return stmt.Schema.Table
	}
	return stmt.Table
}

func (p *Plugin) setTenant(stmt *gorm.Statement, tenantID string) error {
	if stmt == nil {
		return ErrMissingTenantField
	}
	value := stmt.ReflectValue
	if !value.IsValid() {
		return fmt.Errorf("%w: %s", ErrMissingTenantField, p.column)
	}
	return p.setTenantValue(stmt, value, tenantID)
}

func (p *Plugin) setTenantValue(stmt *gorm.Statement, value reflect.Value, tenantID string) error {
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		return p.setTenantValue(stmt, value.Elem(), tenantID)
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			if err := p.setTenantValue(stmt, value.Index(i), tenantID); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("%w: map key must be string", ErrMissingTenantField)
		}
		mapValue := reflect.ValueOf(tenantID)
		elemType := value.Type().Elem()
		if !mapValue.Type().AssignableTo(elemType) {
			if !mapValue.Type().ConvertibleTo(elemType) {
				return fmt.Errorf("%w: map value type %s", ErrMissingTenantField, elemType)
			}
			mapValue = mapValue.Convert(elemType)
		}
		value.SetMapIndex(reflect.ValueOf(p.column), mapValue)
		return nil
	case reflect.Struct:
		if stmt.Schema == nil {
			return fmt.Errorf("%w: %s", ErrMissingTenantField, p.column)
		}
		field := stmt.Schema.LookUpField(p.column)
		if field == nil {
			return fmt.Errorf("%w: %s", ErrMissingTenantField, p.column)
		}
		if err := field.Set(stmt.Context, value, tenantID); err != nil {
			return fmt.Errorf("tenancy: set %s: %w", p.column, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported create dest %s", ErrMissingTenantField, value.Kind())
	}
}
