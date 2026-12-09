package orm

import (
	"context"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// AddToColumn 按主键对数值列执行数据库原子加减，delta 可为正数或负数但不能为零。
// column 只允许安全标识符，应由服务端固定或通过白名单选择；目标不存在返回 ErrNotFound。
func (r *Repo[T]) AddToColumn(ctx context.Context, id uint, column string, delta int64) error {
	if !validDBColumn(column) {
		return errorsx.New(errorsx.CodeValidation, "invalid counter column")
	}
	if delta == 0 {
		return errorsx.New(errorsx.CodeValidation, "counter delta must not be zero")
	}
	result := r.db.WithContext(ctx).Model(new(T)).Where("id = ?", id).
		Update(column, gorm.Expr(column+" + ?", delta))
	if result.Error != nil {
		return errorsx.Wrap(result.Error, errorsx.CodeDB, "counter update failed")
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
