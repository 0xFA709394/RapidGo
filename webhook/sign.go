// Package webhook 提供 Webhook HMAC-SHA256 签名、时间戳校验和 HTTP 中间件。
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidSignature 表示签名格式错误或内容不匹配。
	ErrInvalidSignature = errors.New("webhook: invalid signature")
	// ErrInvalidTimestamp 表示时间戳为空或格式非法。
	ErrInvalidTimestamp = errors.New("webhook: invalid timestamp")
	// ErrTimestampExpired 表示时间戳超出允许的重放窗口，包括过远的未来时间。
	ErrTimestampExpired = errors.New("webhook: timestamp outside tolerance")
)

// Sign 计算请求体的 HMAC-SHA256 十六进制签名。
func Sign(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignTimestamp 计算 timestamp + "." + payload 的签名，用于带重放窗口的 Webhook。
func SignTimestamp(secret, timestamp string, payload []byte) string {
	signed := make([]byte, 0, len(timestamp)+1+len(payload))
	signed = append(signed, timestamp...)
	signed = append(signed, '.')
	signed = append(signed, payload...)
	return Sign(secret, signed)
}

// Verify 常量时间校验十六进制签名，接受裸哈希、sha256= 或 v1= 前缀。
func Verify(secret string, payload []byte, signature string) error {
	if secret == "" {
		return ErrInvalidSignature
	}
	provided, err := decodeSignature(signature)
	if err != nil {
		return err
	}
	expected, err := hex.DecodeString(Sign(secret, payload))
	if err != nil {
		return ErrInvalidSignature
	}
	if !hmac.Equal(provided, expected) {
		return ErrInvalidSignature
	}
	return nil
}

// VerifyTimestamp 校验签名及 Unix 秒或 RFC3339 时间戳，容忍窗口必须大于零。
func VerifyTimestamp(secret, timestamp string, payload []byte, signature string, tolerance time.Duration) error {
	if tolerance <= 0 {
		return ErrInvalidTimestamp
	}
	signedAt, err := parseTimestamp(timestamp)
	if err != nil {
		return err
	}
	age := time.Since(signedAt)
	if age > tolerance || age < -tolerance {
		return ErrTimestampExpired
	}
	return Verify(secret, appendTimestamp(timestamp, payload), signature)
}

func decodeSignature(signature string) ([]byte, error) {
	signature = strings.TrimSpace(signature)
	for _, prefix := range []string{"sha256=", "v1="} {
		if strings.HasPrefix(signature, prefix) {
			signature = strings.TrimPrefix(signature, prefix)
			break
		}
	}
	if len(signature) != sha256.Size*2 {
		return nil, ErrInvalidSignature
	}
	decoded, err := hex.DecodeString(signature)
	if err != nil || len(decoded) != sha256.Size {
		return nil, ErrInvalidSignature
	}
	return decoded, nil
}

func parseTimestamp(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, ErrInvalidTimestamp
	}
	if unix, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Unix(unix, 0), nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, ErrInvalidTimestamp
	}
	return parsed, nil
}

func appendTimestamp(timestamp string, payload []byte) []byte {
	signed := make([]byte, 0, len(timestamp)+1+len(payload))
	signed = append(signed, timestamp...)
	signed = append(signed, '.')
	signed = append(signed, payload...)
	return signed
}
