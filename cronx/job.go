package cronx

import (
	"context"
	"time"
)

// Locker 分布式锁接口：多实例部署时保证任务只在单节点执行。
// cache.RedisLocker 提供 Redis 实现（结构化类型匹配，无需互相引用）。
type Locker interface {
	// Acquire 尝试获取锁；ok=false 表示锁被其他节点持有。
	Acquire(ctx context.Context, name string, ttl time.Duration) (release func(), ok bool, err error)
}

// Job 任务定义。Timeout>0 时为单次执行设置超时；Locker 非空时启用分布式锁。
type Job struct {
	Name    string
	Spec    string // 标准 5 字段 cron 表达式或 @every/@hourly 描述符
	Timeout time.Duration
	Locker  Locker
	Fn      JobFn
}

// jobSpec 内部登记结构。
type jobSpec struct {
	job Job
}
