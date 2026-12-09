package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

const DefaultTokenBytes = 32

// RandomToken 生成 256 位加密安全随机令牌，使用无需转义的 Base64 Raw URL 编码。
func RandomToken() (string, error) {
	return RandomTokenSize(DefaultTokenBytes)
}

// RandomTokenSize 生成指定随机字节数的令牌，允许 16～64 字节。
func RandomTokenSize(size int) (string, error) {
	if size < 16 || size > 64 {
		return "", errors.New("auth: token size must be between 16 and 64 bytes")
	}
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("auth: generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

// HashToken 返回令牌的 SHA-256 十六进制摘要，适合作为数据库唯一索引内容。
// 此快速哈希只适用于高熵随机令牌，不能代替密码的 bcrypt 哈希。
func HashToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// VerifyTokenHash 以常量时间比较令牌与十六进制 SHA-256 摘要。
func VerifyTokenHash(hash, token string) bool {
	if token == "" {
		return false
	}
	expected, err := hex.DecodeString(hash)
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	actual := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(expected, actual[:]) == 1
}
