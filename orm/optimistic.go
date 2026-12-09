package orm

import (
	"context"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// ErrVersionConflict 表示记录已被其他事务修改，当前 Version 不再匹配。
var ErrVersionConflict = errorsx.New(errorsx.CodeConflict, "version conflict")

// UpdateVersion 使用乐观锁更新记录：仅当 Version=expected 时应用 patch 并将 Version+1。
// 记录不存在返回 ErrNotFound，存在但版本不匹配返回 ErrVersionConflict；patch 不会修改调用方 map。
func (r *Repo[T]) UpdateVersion(ctx context.Context, id uint, expected uint64, patch map[string]any) error {
	if len(patch) == 0 {
		return errorsx.New(errorsx.CodeBadRequest, "update patch required")
	}
	updates := make(map[string]any, len(patch)+1)
	for column, value := range patch {
		updates[column] = value
	}
	updates["version"] = gorm.Expr("version + 1")
	result := r.db.WithContext(ctx).Model(new(T)).
		Where("id = ? AND version = ?", id, expected).Updates(updates)
	if result.Error != nil {
		return errorsx.Wrap(result.Error, errorsx.CodeDB, "optimistic update failed")
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var count int64
	if err := r.db.WithContext(ctx).Model(new(T)).Where("id = ?", id).Count(&count).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "check record existence failed")
	}
	if count == 0 {
		return ErrNotFound
	}
	return ErrVersionConflict
}
