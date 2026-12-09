package orm

import (
	"context"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// ErrInsufficientAmount 表示数值列余额不足，原子扣减未执行。
var ErrInsufficientAmount = errorsx.New(errorsx.CodeConflict, "insufficient amount")

// SubtractColumn 仅当数值列当前值大于等于 amount 时执行原子扣减，保证结果不为负数。
// amount 必须为正数；记录不存在返回 ErrNotFound，余额不足返回 ErrInsufficientAmount。
func (r *Repo[T]) SubtractColumn(ctx context.Context, id uint, column string, amount int64) error {
	if !validDBColumn(column) {
		return errorsx.New(errorsx.CodeValidation, "invalid counter column")
	}
	if amount <= 0 {
		return errorsx.New(errorsx.CodeValidation, "subtract amount must be positive")
	}
	result := r.db.WithContext(ctx).Model(new(T)).
		Where("id = ? AND "+column+" >= ?", id, amount).
		Update(column, gorm.Expr(column+" - ?", amount))
	if result.Error != nil {
		return errorsx.Wrap(result.Error, errorsx.CodeDB, "counter subtract failed")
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
	return ErrInsufficientAmount
}
