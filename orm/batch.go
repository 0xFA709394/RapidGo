package orm

import (
	"context"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// CreateBatch 在单个事务中批量创建记录，任一项失败时整批回滚；空切片直接成功。
func (r *Repo[T]) CreateBatch(ctx context.Context, items []*T) error {
	if len(items) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&items).Error; err != nil {
			return errorsx.Wrap(err, errorsx.CodeDB, "batch create failed")
		}
		return nil
	})
}

// DeleteByIDs 在单个事务中按主键批量删除（含软删除语义）。
// 重复 ID 自动去重；任何目标不存在都会回滚并返回 ErrNotFound。
func (r *Repo[T]) DeleteByIDs(ctx context.Context, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	unique := make([]uint, 0, len(ids))
	seen := make(map[uint]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id IN ?", unique).Delete(new(T))
		if result.Error != nil {
			return errorsx.Wrap(result.Error, errorsx.CodeDB, "batch delete failed")
		}
		if result.RowsAffected != int64(len(unique)) {
			return ErrNotFound
		}
		return nil
	})
}
