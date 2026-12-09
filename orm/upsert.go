package orm

import (
	"context"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/rapidgo/rapidgo/errorsx"
)

// Upsert 插入记录；冲突列命中数据库唯一约束时，只更新 updateColumns 指定的列。
// 两组列名都不能为空，避免误写整行或产生无冲突目标的数据库错误。
func (r *Repo[T]) Upsert(ctx context.Context, m *T, conflictColumns, updateColumns []string) error {
	if m == nil {
		return errorsx.New(errorsx.CodeValidation, "upsert model is required")
	}
	if !validUpsertColumns(conflictColumns) {
		return errorsx.New(errorsx.CodeValidation, "upsert conflict columns are required")
	}
	if !validUpsertColumns(updateColumns) {
		return errorsx.New(errorsx.CodeValidation, "upsert update columns are required")
	}
	columns := make([]clause.Column, len(conflictColumns))
	for i, name := range conflictColumns {
		columns[i].Name = name
	}
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   columns,
		DoUpdates: clause.AssignmentColumns(updateColumns),
	}).Create(m).Error
	if err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "upsert failed")
	}
	return nil
}

// UpsertBatch 在单个事务中批量插入或按唯一约束更新，任一项失败时整批回滚。
// 空切片直接成功，nil 元素及列配置错误返回 CodeValidation。
func (r *Repo[T]) UpsertBatch(ctx context.Context, items []*T, conflictColumns, updateColumns []string) error {
	if len(items) == 0 {
		return nil
	}
	if !validUpsertColumns(conflictColumns) {
		return errorsx.New(errorsx.CodeValidation, "upsert conflict columns are required")
	}
	if !validUpsertColumns(updateColumns) {
		return errorsx.New(errorsx.CodeValidation, "upsert update columns are required")
	}
	for _, item := range items {
		if item == nil {
			return errorsx.New(errorsx.CodeValidation, "upsert batch contains nil model")
		}
	}
	columns := make([]clause.Column, len(conflictColumns))
	for i, name := range conflictColumns {
		columns[i].Name = name
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   columns,
			DoUpdates: clause.AssignmentColumns(updateColumns),
		}).Create(&items).Error; err != nil {
			return errorsx.Wrap(err, errorsx.CodeDB, "batch upsert failed")
		}
		return nil
	})
}

func validUpsertColumns(columns []string) bool {
	if len(columns) == 0 {
		return false
	}
	for _, column := range columns {
		if strings.TrimSpace(column) == "" {
			return false
		}
	}
	return true
}
