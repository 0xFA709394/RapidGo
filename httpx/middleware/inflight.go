package middleware

import (
	"github.com/rapidgo/rapidgo/httpx"
)

// InflightLimit 限制并发处理中的请求数；超过上限返回 503 并设置 Retry-After。
func InflightLimit(max int) httpx.Middleware { return httpx.InflightLimit(max) }
