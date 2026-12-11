// Package health 健康检查聚合：liveness（/healthz，进程存活）与
// readiness（/readyz，依赖探活聚合）。业务组件实现 Checker 并注册后，
// /readyz 会对全部依赖逐项探活，任一失败返回 503。
package health

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
)

// Checker 依赖探活接口。orm.DB 与 cache.Client 已内置实现。
type Checker interface {
	HealthCheck(ctx context.Context) error
}

// CheckerFunc 函数式适配。
type CheckerFunc func(ctx context.Context) error

// HealthCheck 实现 Checker 接口。
func (f CheckerFunc) HealthCheck(ctx context.Context) error { return f(ctx) }

// Registry 探活注册中心。
type Registry struct {
	mu            sync.RWMutex
	items         map[string]Checker
	ready         atomic.Bool
	metrics       *metrics.Metrics
	cacheTTL      time.Duration
	maxConcurrent int
	timeout       time.Duration

	cacheMu      sync.Mutex
	cacheUntil   time.Time
	cacheResults map[string]error
}

// New 创建注册中心，初始状态为就绪。
func New() *Registry {
	r := &Registry{items: map[string]Checker{}}
	r.ready.Store(true)
	return r
}

// WithCache 缓存探活结果 ttl；0 表示不缓存。缓存会推迟故障发现，按探针频率权衡。
func (r *Registry) WithCache(ttl time.Duration) *Registry {
	if ttl < 0 {
		ttl = 0
	}
	r.cacheTTL = ttl
	return r
}

// WithTimeout 设置单次 Check 的总超时；d<=0 使用默认 5s。
func (r *Registry) WithTimeout(d time.Duration) *Registry {
	if d < 0 {
		d = 0
	}
	r.timeout = d
	return r
}

// WithConcurrency 限制并发探活的依赖数；n<=0 表示不限制。
func (r *Registry) WithConcurrency(n int) *Registry {
	if n < 0 {
		n = 0
	}
	r.maxConcurrent = n
	return r
}

// WithMetrics 绑定健康检查指标。
func (r *Registry) WithMetrics(m *metrics.Metrics) *Registry {
	r.metrics = m
	if m != nil {
		m.SetHealthReady(r.ready.Load())
	}
	return r
}

// SetReady 切换实例是否接收业务流量。置 false 后 readiness 返回 503，
// liveness 保持 200，可用于发布摘流；依赖 Checker 仍由 Check 独立执行。
func (r *Registry) SetReady(ready bool) {
	r.ready.Store(ready)
	r.metrics.SetHealthReady(ready)
}

// Register 登记依赖探活项（如 "db"、"cache"）。
func (r *Registry) Register(name string, c Checker) {
	if name == "" || c == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[name] = c
	r.cacheMu.Lock()
	r.cacheUntil = time.Time{}
	r.cacheResults = nil
	r.cacheMu.Unlock()
}

// Check 并发探活全部依赖（单次调用总超时 5s），超时的未完成项返回 ctx 错误。
func (r *Registry) Check(ctx context.Context) map[string]error {
	if r.cacheTTL > 0 {
		r.cacheMu.Lock()
		if time.Now().Before(r.cacheUntil) {
			cached := cloneErrors(r.cacheResults)
			r.cacheMu.Unlock()
			return cached
		}
		r.cacheMu.Unlock()
	}
	timeout := r.timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r.mu.RLock()
	items := make(map[string]Checker, len(r.items))
	for k, v := range r.items {
		items[k] = v
	}
	r.mu.RUnlock()

	type result struct {
		name string
		err  error
	}
	resultCh := make(chan result, len(items))
	var sem chan struct{}
	if r.maxConcurrent > 0 {
		sem = make(chan struct{}, r.maxConcurrent)
	}
	for name, checker := range items {
		go func() {
			if sem != nil {
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					resultCh <- result{name: name, err: ctx.Err()}
					return
				}
			}
			started := time.Now()
			err := checkHealth(ctx, checker)
			r.metrics.RecordHealthCheck(name, time.Since(started), err)
			resultCh <- result{name: name, err: err}
		}()
	}
	results := make(map[string]error, len(items))
	for range items {
		select {
		case result := <-resultCh:
			results[result.name] = result.err
		case <-ctx.Done():
			for name := range items {
				if _, ok := results[name]; !ok {
					results[name] = ctx.Err()
				}
			}
			return results
		}
	}
	if r.cacheTTL > 0 {
		r.cacheMu.Lock()
		r.cacheResults = cloneErrors(results)
		r.cacheUntil = time.Now().Add(r.cacheTTL)
		r.cacheMu.Unlock()
	}
	return results
}

func cloneErrors(src map[string]error) map[string]error {
	dst := make(map[string]error, len(src))
	for name, err := range src {
		dst[name] = err
	}
	return dst
}

func checkHealth(ctx context.Context, checker Checker) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("health check panic: %v", recovered)
		}
	}()
	return checker.HealthCheck(ctx)
}

// LiveHandler liveness 探针：进程存活即返回 200。
func (r *Registry) LiveHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

// ReadyHandler readiness 探针：全部依赖探活通过返回 200，否则 503 并列出失败项。
func (r *Registry) ReadyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !r.ready.Load() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "draining"})
			return
		}
		results := r.Check(req.Context())
		failed := map[string]string{}
		for name, err := range results {
			if err != nil {
				failed[name] = err.Error()
			}
		}
		if len(failed) > 0 {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]any{"status": "unavailable", "failed": failed})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
