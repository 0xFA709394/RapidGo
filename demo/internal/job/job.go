package job

import (
	"context"

	"github.com/rapidgo/rapidgo/cronx"
)

// Register 登记全部定时任务。spec 为标准 5 字段 cron 或 @every/@hourly 描述符。
func Register(s *cronx.Server) error {
	return s.Add("demo-tick", "@every 1m", func(ctx context.Context) error {
		// 示例任务：在此编写业务逻辑；组件停机时 ctx 被取消，应尽快返回
		return nil
	})
}
