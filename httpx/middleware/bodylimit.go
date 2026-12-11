package middleware

import "github.com/rapidgo/rapidgo/httpx"

// BodyLimit 限制请求体字节数；超限返回 413。maxBytes<=0 不限制。
func BodyLimit(maxBytes int64) httpx.Middleware { return httpx.BodyLimit(maxBytes) }
