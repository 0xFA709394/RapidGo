package mq

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/idempotency"
)

// HeaderEventID 是跨 Outbox 和消费者使用的稳定事件 ID Header。
const HeaderEventID = "x-rapidgo-event-id"

// ErrEventIDRequired 表示去重处理器无法取得稳定事件 ID。
var ErrEventIDRequired = errors.New("mq: event id required for idempotent handler")

// IdempotencyOptions 配置消费去重。Namespace 必须是稳定的消费者或消费组名称。
type IdempotencyOptions struct {
	Namespace    string
	TTL          time.Duration
	LockTTL      time.Duration
	WaitInterval time.Duration
	KeyFunc      func(msg Message) string
}

// NewIdempotentHandler 按 Namespace + Topic + EventID 去重。并发的同一事件只执行一次，
// 处理失败释放锁以允许重试，处理成功后在 TTL 内跳过重复投递。
func NewIdempotentHandler(next Handler, store idempotency.Store, opts IdempotencyOptions) (Handler, error) {
	if next == nil {
		return nil, errors.New("mq: nil idempotent handler")
	}
	if store == nil {
		return nil, errors.New("mq: nil idempotency store")
	}
	if opts.Namespace == "" {
		return nil, errors.New("mq: idempotency namespace required")
	}
	if opts.TTL <= 0 {
		opts.TTL = 7 * 24 * time.Hour
	}
	if opts.LockTTL <= 0 {
		opts.LockTTL = 2 * time.Minute
	}
	if opts.WaitInterval <= 0 {
		opts.WaitInterval = 10 * time.Millisecond
	}
	if opts.KeyFunc == nil {
		opts.KeyFunc = func(msg Message) string { return msg.Headers[HeaderEventID] }
	}
	return func(ctx context.Context, msg Message) error {
		eventID := opts.KeyFunc(msg)
		if eventID == "" {
			return ErrEventIDRequired
		}
		hash := sha256.Sum256([]byte(opts.Namespace + "\x00" + msg.Topic + "\x00" + eventID))
		key := "rapidgo:mq:idempotency:" + hex.EncodeToString(hash[:])
		token := uuid.NewString()
		fingerprintHash := sha256.Sum256(msg.Value)
		fingerprint := hex.EncodeToString(fingerprintHash[:])
		claimed, err := store.Claim(ctx, key, token, fingerprint, opts.LockTTL)
		for err == nil && !claimed {
			if _, ok, loadErr := store.Load(ctx, key); loadErr != nil {
				return loadErr
			} else if ok {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(opts.WaitInterval):
			}
			claimed, err = store.Claim(ctx, key, token, fingerprint, opts.LockTTL)
		}
		if err != nil {
			return fmt.Errorf("mq: claim event %s: %w", eventID, err)
		}
		completed := false
		defer func() {
			if !completed {
				_ = store.Release(ctx, key, token)
			}
		}()
		if err := next(ctx, msg); err != nil {
			return err
		}
		stored, err := store.Complete(ctx, key, token, idempotency.Response{Status: 200}, opts.TTL)
		if err != nil {
			return fmt.Errorf("mq: complete event %s: %w", eventID, err)
		}
		if !stored {
			return fmt.Errorf("mq: event %s idempotency ownership expired", eventID)
		}
		completed = true
		return nil
	}, nil
}
