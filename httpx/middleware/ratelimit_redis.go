package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"

	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/metrics"
)

// RateLimitKeyFunc 返回限流主体，例如 IP、用户 ID、租户 ID 或 API Key ID。
type RateLimitKeyFunc func(r *http.Request) string

// RedisRateLimitOptions 配置分布式固定窗口限流。零值默认每分钟 60 次、按 IP。
type RedisRateLimitOptions struct {
	Limit     int
	Window    time.Duration
	KeyPrefix string
	KeyFunc   RateLimitKeyFunc
	FailOpen  bool
	Metrics   *metrics.Metrics
}

const redisRateLimitScript = `
local current = redis.call('INCR', KEYS[1])
if current == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = ARGV[1]
end
return {current, ttl}
`

// RedisRateLimit 使用 Redis Lua 原子 INCR+TTL 实现多实例固定窗口限流。
// Redis 故障默认 fail-closed；FailOpen=true 时跳过限流并继续业务。
func RedisRateLimit(client *redisx.Client, opts RedisRateLimitOptions) httpx.Middleware {
	if opts.Limit <= 0 {
		opts.Limit = 60
	}
	if opts.Window <= 0 {
		opts.Window = time.Minute
	}
	if opts.KeyPrefix == "" {
		opts.KeyPrefix = "rapidgo:ratelimit:"
	}
	if opts.KeyFunc == nil {
		opts.KeyFunc = RateLimitByIP
	}
	windowMS := opts.Window.Milliseconds()
	if windowMS < 1 {
		windowMS = 1
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if client == nil {
				if opts.FailOpen {
					next.ServeHTTP(w, r)
					return
				}
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "rate limiter unavailable", nil, nil)
				return
			}
			path := r.Pattern
			if path == "" {
				path = r.URL.Path
			}
			identity := opts.KeyFunc(r)
			hash := sha256.Sum256([]byte(r.Method + "\x00" + path + "\x00" + identity))
			key := opts.KeyPrefix + hex.EncodeToString(hash[:])
			result, err := client.Eval(r.Context(), redisRateLimitScript, []string{key}, windowMS).Int64Slice()
			if err != nil {
				opts.Metrics.RecordRateLimitRejection("redis", "error")
				if opts.FailOpen {
					next.ServeHTTP(w, r)
					return
				}
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "rate limiter unavailable", nil, nil)
				return
			}
			count, ttl := result[0], result[1]
			remaining := int64(opts.Limit) - count
			if remaining < 0 {
				remaining = 0
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(opts.Limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Duration(ttl)*time.Millisecond).Unix(), 10))
			if count > int64(opts.Limit) {
				opts.Metrics.RecordRateLimitRejection("redis", "limit")
				retrySeconds := (ttl + 999) / 1000
				w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
				_ = httpx.WriteEnvelope(w, http.StatusTooManyRequests, errorsx.CodeTooManyRequests, "too many requests", nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RateLimitByIP 按客户端 IP 限流。
func RateLimitByIP(r *http.Request) string { return "ip:" + ClientIP(r) }

// RateLimitByUser 优先按统一 Principal 用户 ID，匿名请求回退到 IP。
func RateLimitByUser(r *http.Request) string {
	principal, _ := auth.PrincipalFrom(r.Context())
	if principal.UserID != "" {
		return "user:" + principal.UserID
	}
	return RateLimitByIP(r)
}
