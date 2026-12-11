package idgen

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

const defaultAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// RandomString 使用 crypto/rand 从 alphabet 中均匀采样生成随机字符串。
// alphabet 为空时使用大小写字母数字；字符集至少包含 2 个不同字符。
func RandomString(length int, alphabet string) (string, error) {
	if length <= 0 || length > 1024 {
		return "", fmt.Errorf("idgen: random length must be 1-1024")
	}
	if alphabet == "" {
		alphabet = defaultAlphabet
	}
	seen := map[byte]bool{}
	runes := make([]byte, 0, len(alphabet))
	for i := 0; i < len(alphabet); i++ {
		if seen[alphabet[i]] {
			continue
		}
		seen[alphabet[i]] = true
		runes = append(runes, alphabet[i])
	}
	if len(runes) < 2 {
		return "", fmt.Errorf("idgen: alphabet must contain at least 2 distinct characters")
	}
	max := big.NewInt(int64(len(runes)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("idgen: random: %w", err)
		}
		out[i] = runes[n.Int64()]
	}
	return string(out), nil
}
