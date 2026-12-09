package cronx

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"
)

// Locker 分布式锁接口：多实例部署时保证任务只在单节点执行。
// cache.RedisLocker 提供 Redis 实现（结构化类型匹配，无需互相引用）。
type Locker interface {
	// Acquire 尝试获取锁；ok=false 表示锁被其他节点持有。
	Acquire(ctx context.Context, name string, ttl time.Duration) (release func(), ok bool, err error)
}

// RenewingLocker 是可选的锁续约接口；cache.RedisLocker 已实现。
// 任务运行期间 cron 会按 LockRenewInterval 调用 Renew，续约失败会取消任务 Context。
type RenewingLocker interface {
	Locker
	Renew(ctx context.Context, name string, ttl time.Duration) error
}

// Job 任务定义。Timeout>0 时为单次执行设置超时；Locker 非空时启用分布式锁。
type Job struct {
	Name              string
	Spec              string // 标准 5 字段 cron 表达式或 @every/@hourly 描述符
	Timeout           time.Duration
	Locker            Locker
	LockRenewInterval time.Duration // 默认锁 TTL 的 1/3；仅 RenewingLocker 生效
	Fn                JobFn
}

// JobInfo 是任务定义与调度状态的安全快照，不包含任务函数或锁实现。
type JobInfo struct {
	Name              string        `json:"name"`
	Spec              string        `json:"spec"`
	Timeout           time.Duration `json:"timeout"`
	LockRenewInterval time.Duration `json:"lock_renew_interval"`
	DistributedLock   bool          `json:"distributed_lock"`
	NextRun           time.Time     `json:"next_run"`
}

// Jobs 按注册顺序返回任务快照；NextRun 在调度器启动前或停止后为零值。
func (s *Server) Jobs() []JobInfo {
	infos := make([]JobInfo, 0, len(s.jobs))
	for _, js := range s.jobs {
		info := JobInfo{
			Name:              js.job.Name,
			Spec:              js.job.Spec,
			Timeout:           js.job.Timeout,
			LockRenewInterval: js.job.LockRenewInterval,
			DistributedLock:   js.job.Locker != nil,
		}
		if s.running.Load() && s.c != nil && js.entryID != 0 {
			info.NextRun = s.c.Entry(js.entryID).Next
		}
		infos = append(infos, info)
	}
	return infos
}

// jobSpec 内部登记结构。
type jobSpec struct {
	job     Job
	entryID cron.EntryID
}
