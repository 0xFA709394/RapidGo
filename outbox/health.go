package outbox

import (
	"context"
	"fmt"
)

// HealthCheck 校验 Outbox 表结构，并在 Pending 超过 MaxPending 时返回错误。
func (r *Relay) HealthCheck(ctx context.Context) error {
	if err := r.validateReady(ctx); err != nil {
		return err
	}
	if r.maxPending <= 0 {
		return nil
	}
	stats, err := r.Stats(ctx)
	if err != nil {
		return err
	}
	if stats.Pending > r.maxPending {
		return fmt.Errorf("outbox: pending %d exceeds limit %d", stats.Pending, r.maxPending)
	}
	return nil
}
