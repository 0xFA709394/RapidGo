package orm

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
)

// ErrNotFound 业务语义的未找到（errorsx.CodeNotFound 语义，可直接作为处理器返回值）。
var ErrNotFound = errorsx.New(errorsx.CodeNotFound, "record not found")

// Repo 基于 Go 泛型的通用仓储基类：覆盖单表 CRUD + 分页，
// 消除各实体的样板代码。复杂查询通过 Q() 拿到带上下文的 *gorm.DB 自由组合。
//
//	type userRepo = orm.Repo[model.User]
//	repo := orm.NewRepo[model.User](db)
//	repo.Create(ctx, &u)
//	u, err := repo.GetByID(ctx, 1)
type Repo[T any] struct {
	db *gorm.DB
}

// NewRepo 创建仓储。db 传 *orm.DB 内嵌的 *gorm.DB（或其 WithContext 结果）。
func NewRepo[T any](db *gorm.DB) *Repo[T] {
	return &Repo[T]{db: db}
}

// Q 返回携带上下文的原始查询入口（自由组合条件/关联/事务）。
func (r *Repo[T]) Q(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx)
}

// Tx 在数据库事务中执行 fn，事务内的 Repo 方法自动复用同一事务连接。
// fn 返回 error 或发生 panic 时回滚，否则提交；业务错误原样返回。
func (r *Repo[T]) Tx(ctx context.Context, fn func(txRepo *Repo[T]) error) error {
	if fn == nil {
		return errorsx.New(errorsx.CodeValidation, "transaction function is required")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(NewRepo[T](tx))
	})
}

// Create 插入一条记录（回填自增 ID / 时间戳）。
func (r *Repo[T]) Create(ctx context.Context, m *T) error {
	if err := r.db.WithContext(ctx).Create(m).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "create failed")
	}
	return nil
}

// GetByID 按主键查询；未找到返回 ErrNotFound。
func (r *Repo[T]) GetByID(ctx context.Context, id uint) (*T, error) {
	var m T
	if err := r.db.WithContext(ctx).First(&m, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, errorsx.Wrap(err, errorsx.CodeDB, "query failed")
	}
	return &m, nil
}

// ListCondition 查询的可选条件，可用于列表、单条查询与存在性判断。
type ListCondition func(q *gorm.DB) *gorm.DB

// First 按主键顺序查询第一条满足条件的记录；未找到返回 ErrNotFound。
func (r *Repo[T]) First(ctx context.Context, conds ...ListCondition) (*T, error) {
	q := r.db.WithContext(ctx).Model(new(T))
	for _, cond := range conds {
		q = cond(q)
	}
	var m T
	if err := q.First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, errorsx.Wrap(err, errorsx.CodeDB, "query failed")
	}
	return &m, nil
}

// Exists 判断是否存在满足条件的记录，使用 SELECT 1 LIMIT 1 避免统计全部匹配行。
func (r *Repo[T]) Exists(ctx context.Context, conds ...ListCondition) (bool, error) {
	q := r.db.WithContext(ctx).Model(new(T))
	for _, cond := range conds {
		q = cond(q)
	}
	var marker int
	if err := q.Select("1").Limit(1).Scan(&marker).Error; err != nil {
		return false, errorsx.Wrap(err, errorsx.CodeDB, "exists query failed")
	}
	return marker == 1, nil
}

// List 分页查询（升序按主键），返回当前页数据与总数。
// conds 用于追加 WHERE/预加载等条件。
func (r *Repo[T]) List(ctx context.Context, page, size int, conds ...ListCondition) ([]T, int64, error) {
	q := r.db.WithContext(ctx).Model(new(T))
	for _, c := range conds {
		q = c(q)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, errorsx.Wrap(err, errorsx.CodeDB, "count failed")
	}
	var list []T
	if err := Page(q.Order("id DESC"), page, size).Find(&list).Error; err != nil {
		return nil, 0, errorsx.Wrap(err, errorsx.CodeDB, "list failed")
	}
	return list, total, nil
}

// Update 按主键更新指定列（map 键为列名）；目标不存在返回 ErrNotFound。
// 同值更新即使数据库返回 0 RowsAffected，只要记录存在也视为成功。
func (r *Repo[T]) Update(ctx context.Context, id uint, patch map[string]any) error {
	res := r.db.WithContext(ctx).Model(new(T)).Where("id = ?", id).Updates(patch)
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "update failed")
	}
	if res.RowsAffected == 0 {
		var count int64
		if err := r.db.WithContext(ctx).Model(new(T)).Where("id = ?", id).Count(&count).Error; err != nil {
			return errorsx.Wrap(err, errorsx.CodeDB, "check record existence failed")
		}
		if count == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// Delete 按主键删除（GORM 含 DeletedAt 字段时为软删除）；目标不存在返回 ErrNotFound。
func (r *Repo[T]) Delete(ctx context.Context, id uint) error {
	res := r.db.WithContext(ctx).Delete(new(T), id)
	if res.Error != nil {
		return errorsx.Wrap(res.Error, errorsx.CodeDB, "delete failed")
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// Restore 按主键恢复软删除记录；记录不存在、未删除或模型不支持软删除时返回错误。
// 重复恢复与恢复不存在的 ID 均返回 ErrNotFound。
func (r *Repo[T]) Restore(ctx context.Context, id uint) error {
	result := r.db.WithContext(ctx).Unscoped().Model(new(T)).Where("id = ? AND deleted_at IS NOT NULL", id).Update("deleted_at", nil)
	if result.Error != nil {
		return errorsx.Wrap(result.Error, errorsx.CodeDB, "restore failed")
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// Count 按条件计数。
func (r *Repo[T]) Count(ctx context.Context, conds ...ListCondition) (int64, error) {
	q := r.db.WithContext(ctx).Model(new(T))
	for _, c := range conds {
		q = c(q)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return 0, errorsx.Wrap(err, errorsx.CodeDB, "count failed")
	}
	return n, nil
}

// Timestamps 可嵌入的时间戳字段组（含软删除）。
type Timestamps struct {
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`
}
