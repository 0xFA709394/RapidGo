package mq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/metrics"
)

const (
	// HeaderRetryAttempt 记录本次处理是第几次尝试，从 1 开始。
	HeaderRetryAttempt = "x-rapidgo-retry-attempt"
	// HeaderOriginalTopic 在死信消息中记录原始 topic。
	HeaderOriginalTopic = "x-rapidgo-original-topic"
	// HeaderLastError 在死信消息中记录最后一次处理错误。
	HeaderLastError = "x-rapidgo-last-error"
	// HeaderDeadLetteredAt 在死信消息中记录死信投递时间。
	HeaderDeadLetteredAt = "x-rapidgo-dead-lettered-at"
)

// PermanentError 标记不应重试的业务错误，例如消息格式或校验错误。
type PermanentError struct {
	Err error
}

func (e *PermanentError) Error() string {
	if e.Err == nil {
		return "mq: permanent handler error"
	}
	return e.Err.Error()
}

func (e *PermanentError) Unwrap() error { return e.Err }

// MarkPermanent 标记错误为永久失败；重试处理器会立即按最终失败处理。
func MarkPermanent(err error) error {
	if err == nil {
		return nil
	}
	var permanent *PermanentError
	if errors.As(err, &permanent) {
		return err
	}
	return &PermanentError{Err: err}
}

// RetryOptions 控制消息处理重试和死信行为。零值使用默认值。
type RetryOptions struct {
	MaxAttempts     int
	InitialBackoff  time.Duration
	MaxBackoff      time.Duration
	DeadLetterTopic string
	Publisher       Bus
	Logger          *slog.Logger
	Metrics         *metrics.Metrics
}

// RetryOptionsFromConfig 从全局 MQ 配置构造重试选项；publisher 仅在使用死信时需要。
func RetryOptionsFromConfig(cfg config.MQ, publisher Bus, log *slog.Logger) RetryOptions {
	return RetryOptions{
		MaxAttempts:     cfg.RetryMaxAttempts,
		InitialBackoff:  cfg.RetryInitialBackoff,
		MaxBackoff:      cfg.RetryMaxBackoff,
		DeadLetterTopic: cfg.DeadLetterTopic,
		Publisher:       publisher,
		Logger:          log,
	}
}

// SubscribeOptionsFromConfig 从全局 MQ 配置构造订阅参数，name 作为默认消费组。
func SubscribeOptionsFromConfig(cfg config.MQ, topic, name string) SubscribeOptions {
	return SubscribeOptions{Topic: topic, Group: name, Concurrency: cfg.ConsumerConcurrency}
}

// NewRetryHandler 包装消费者处理器：临时错误按指数退避重试，达到 MaxAttempts
// 或遇到 PermanentError 后可发布到死信 topic。死信发布后返回 nil，使 Kafka 提交原消息位点。
func NewRetryHandler(next Handler, opts RetryOptions) (Handler, error) {
	if next == nil {
		return nil, errors.New("mq: nil retry handler")
	}
	if opts.MaxAttempts < 0 || opts.InitialBackoff < 0 || opts.MaxBackoff < 0 {
		return nil, errors.New("mq: retry options must not be negative")
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 5
	}
	if opts.InitialBackoff == 0 {
		opts.InitialBackoff = 100 * time.Millisecond
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = 5 * time.Second
	}
	if opts.MaxBackoff < opts.InitialBackoff {
		opts.MaxBackoff = opts.InitialBackoff
	}
	if opts.DeadLetterTopic != "" && opts.Publisher == nil {
		return nil, errors.New("mq: dead-letter publisher required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	return func(ctx context.Context, msg Message) error {
		for attempt := 1; attempt <= opts.MaxAttempts; attempt++ {
			attemptMsg := cloneMessage(msg)
			attemptMsg.Headers[HeaderRetryAttempt] = strconv.Itoa(attempt)
			err := next(ctx, attemptMsg)
			if err == nil {
				return nil
			}
			var permanent *PermanentError
			final := attempt == opts.MaxAttempts || errors.As(err, &permanent)
			if !final {
				backoff := retryBackoff(opts.InitialBackoff, opts.MaxBackoff, attempt)
				opts.Logger.Warn("message handler failed, retrying",
					"topic", msg.Topic, "attempt", attempt, "backoff", backoff, "err", err)
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					return ctx.Err()
				case <-timer.C:
				}
				continue
			}
			if opts.DeadLetterTopic == "" {
				return err
			}
			deadLetter := cloneMessage(msg)
			deadLetter.Topic = opts.DeadLetterTopic
			deadLetter.Headers[HeaderRetryAttempt] = strconv.Itoa(attempt)
			deadLetter.Headers[HeaderOriginalTopic] = msg.Topic
			deadLetter.Headers[HeaderLastError] = err.Error()
			deadLetter.Headers[HeaderDeadLetteredAt] = time.Now().UTC().Format(time.RFC3339Nano)
			if publishErr := opts.Publisher.Publish(ctx, deadLetter); publishErr != nil {
				return fmt.Errorf("mq: publish dead letter after %d attempts: %w (handler: %v)", attempt, publishErr, err)
			}
			opts.Metrics.RecordMQDeadLetter(msg.Topic)
			opts.Logger.Error("message moved to dead letter",
				"topic", msg.Topic, "dead_letter_topic", opts.DeadLetterTopic, "attempt", attempt, "err", err)
			return nil
		}
		return nil
	}, nil
}

func retryBackoff(initial, maximum time.Duration, attempt int) time.Duration {
	backoff := initial
	for i := 1; i < attempt && backoff < maximum; i++ {
		if backoff > maximum/2 {
			return maximum
		}
		backoff *= 2
	}
	if backoff > maximum {
		return maximum
	}
	return backoff
}

func cloneMessage(msg Message) Message {
	clone := msg
	clone.Headers = make(map[string]string, len(msg.Headers)+4)
	for key, value := range msg.Headers {
		clone.Headers[key] = value
	}
	return clone
}
