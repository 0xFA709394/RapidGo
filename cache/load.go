package cache

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"sync"
	"time"
)

// Loader 从数据库或下游服务加载缓存未命中的值。
type Loader[T any] func(ctx context.Context) (T, error)

// LoadOptions 控制缓存回填。TTL<=0 表示不过期；Jitter 为正时，
// 实际过期时间在 [TTL, TTL+Jitter] 内随机选择，降低热点 key 同时失效的风险。
type LoadOptions struct {
	TTL    time.Duration
	Jitter time.Duration
}

type loadCall struct {
	done  chan struct{}
	value any
	err   error
}

type clientLoads struct {
	mu    sync.Mutex
	calls map[string]*loadCall
}

// GetOrLoad 按 Cache-Aside 模式读取 JSON 缓存：命中时直接返回，未命中时调用 loader
// 并写入缓存。同一进程内相同 key 和结果类型的并发 miss 只执行一次 loader。
func GetOrLoad[T any](ctx context.Context, client *Client, key string, ttl time.Duration, loader Loader[T]) (T, error) {
	return GetOrLoadWithOptions(ctx, client, key, LoadOptions{TTL: ttl}, loader)
}

// GetOrLoadWithOptions 与 GetOrLoad 相同，并支持通过 LoadOptions 添加过期时间抖动。
func GetOrLoadWithOptions[T any](ctx context.Context, client *Client, key string, options LoadOptions, loader Loader[T]) (T, error) {
	var zero T
	if client == nil {
		return zero, errors.New("cache: nil client")
	}
	if loader == nil {
		return zero, errors.New("cache: nil loader")
	}
	ttl, err := loadTTL(options)
	if err != nil {
		return zero, err
	}
	var cached T
	if err := client.JSONGet(ctx, key, &cached); err == nil {
		return cached, nil
	} else if !errors.Is(err, ErrNotFound) {
		return zero, err
	}

	typeOfT := reflect.TypeFor[T]()
	flightKey := typeOfT.String() + "\x00" + key
	value, err := client.loads.call(ctx, flightKey, func() (any, error) {
		loaded, err := loader(ctx)
		if err != nil {
			return zero, err
		}
		if err := client.JSONSet(ctx, key, loaded, ttl); err != nil {
			return loaded, fmt.Errorf("cache: store loaded value: %w", err)
		}
		return loaded, nil
	})
	if err != nil {
		if loaded, ok := value.(T); ok {
			return loaded, err
		}
		return zero, err
	}
	if value == nil {
		return zero, nil
	}
	loaded, ok := value.(T)
	if !ok {
		return zero, fmt.Errorf("cache: unexpected loaded type %T, want %s", value, typeOfT)
	}
	return loaded, nil
}

func loadTTL(options LoadOptions) (time.Duration, error) {
	if options.Jitter < 0 {
		return 0, errors.New("cache: negative ttl jitter")
	}
	if options.TTL <= 0 || options.Jitter == 0 {
		return options.TTL, nil
	}
	const maxDuration = time.Duration(1<<63 - 1)
	if options.TTL > maxDuration-options.Jitter {
		return 0, errors.New("cache: ttl and jitter overflow duration")
	}
	return options.TTL + time.Duration(rand.Int64N(int64(options.Jitter)+1)), nil
}

func (l *clientLoads) call(ctx context.Context, key string, loader func() (any, error)) (value any, err error) {
	l.mu.Lock()
	if call, ok := l.calls[key]; ok {
		l.mu.Unlock()
		select {
		case <-call.done:
			return call.value, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if l.calls == nil {
		l.calls = map[string]*loadCall{}
	}
	call := &loadCall{done: make(chan struct{})}
	l.calls[key] = call
	l.mu.Unlock()

	defer func() {
		recovered := recover()
		if recovered != nil {
			call.err = fmt.Errorf("cache: loader panic: %v", recovered)
		} else {
			call.value, call.err = value, err
		}
		l.mu.Lock()
		delete(l.calls, key)
		close(call.done)
		l.mu.Unlock()
		if recovered != nil {
			panic(recovered)
		}
	}()
	return loader()
}
