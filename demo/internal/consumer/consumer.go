package consumer

import (
	"context"

	"github.com/rapidgo/rapidgo/mq"
)

// HandleNotice "notice" topic 消费处理示例。
// kafka 模式下返回 error 不提交位移（消息重投），memory 模式仅记录错误。
func HandleNotice(ctx context.Context, m mq.Message) error {
	// TODO: 业务处理
	return nil
}
