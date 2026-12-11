// Package retryafter 解析 HTTP Retry-After 响应头。
package retryafter

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Parse 支持秒数和 HTTP-date；无效、过去或零值返回 0。
func Parse(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		delay := at.Sub(now)
		if delay <= 0 {
			return 0
		}
		return delay
	}
	return 0
}
