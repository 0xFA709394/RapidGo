package orm

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"gorm.io/gorm"
)

// ReadWrite 是 GORM 读写分离插件：Query/Row 回调按轮询选择只读副本，
// 写操作与事务始终使用主库。副本延迟属于正常现象，强一致读取请使用 WithPrimary。
type ReadWrite struct {
	primary  *gorm.DB
	replicas []*gorm.DB
	next     atomic.Uint64
}

var _ gorm.Plugin = (*ReadWrite)(nil)

// NewReadWrite 创建读写分离插件。replicas 为空时退化为只使用主库。
func NewReadWrite(primary *gorm.DB, replicas ...*gorm.DB) (*ReadWrite, error) {
	if primary == nil {
		return nil, errors.New("orm: primary db required")
	}
	for i, replica := range replicas {
		if replica == nil {
			return nil, fmt.Errorf("orm: replica %d is nil", i)
		}
	}
	return &ReadWrite{primary: primary, replicas: replicas}, nil
}

// Name 实现 gorm.Plugin。
func (rw *ReadWrite) Name() string { return "rapidgo:readwrite" }

// Initialize 注册查询回调。
func (rw *ReadWrite) Initialize(db *gorm.DB) error {
	if db == nil {
		return errors.New("orm: nil db")
	}
	rw.primary = db
	if err := db.Callback().Query().Before("gorm:query").Register("rapidgo:readwrite:query", rw.route); err != nil {
		return fmt.Errorf("orm: register read write query callback: %w", err)
	}
	if err := db.Callback().Row().Before("gorm:row").Register("rapidgo:readwrite:row", rw.route); err != nil {
		return fmt.Errorf("orm: register read write row callback: %w", err)
	}
	return nil
}

// ReplicaCount 返回副本数。
func (rw *ReadWrite) ReplicaCount() int { return len(rw.replicas) }

// Ping 检查主库与全部副本连通性。
func (rw *ReadWrite) Ping(ctx context.Context) error {
	dbs := append([]*gorm.DB{rw.primary}, rw.replicas...)
	for i, db := range dbs {
		sqlDB, err := db.DB()
		if err != nil {
			return fmt.Errorf("orm: read write ping db %d: %w", i, err)
		}
		if err := sqlDB.PingContext(ctx); err != nil {
			return fmt.Errorf("orm: read write ping db %d: %w", i, err)
		}
	}
	return nil
}

func (rw *ReadWrite) route(db *gorm.DB) {
	if db == nil || db.Statement == nil || len(rw.replicas) == 0 {
		return
	}
	ctx := db.Statement.Context
	if IsPrimary(ctx) {
		return
	}
	if isTransaction(db.Statement.ConnPool) {
		return
	}
	index := int((rw.next.Add(1) - 1) % uint64(len(rw.replicas)))
	replica := rw.replicas[index]
	if replica == nil || replica.ConnPool == nil {
		return
	}
	db.Statement.ConnPool = replica.ConnPool
}

type transactionConn interface {
	Commit() error
	Rollback() error
}

func isTransaction(conn any) bool {
	_, ok := conn.(transactionConn)
	return ok
}

type primaryKey struct{}

// WithPrimary 强制当前 context 的查询走主库，用于写后立即读等强一致场景。
func WithPrimary(ctx context.Context) context.Context {
	return context.WithValue(ctx, primaryKey{}, true)
}

// IsPrimary 判断 context 是否要求主库读取。
func IsPrimary(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	force, _ := ctx.Value(primaryKey{}).(bool)
	return force
}
