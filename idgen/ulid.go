package idgen

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID 生成当前时间的 ULID（48 位毫秒时间戳 + 80 位随机数）。
func NewULID() (string, error) { return NewULIDAt(time.Now()) }

// NewULIDAt 生成指定时间的 ULID。
func NewULIDAt(t time.Time) (string, error) {
	ms := t.UnixMilli()
	if ms < 0 || ms >= 1<<48 {
		return "", fmt.Errorf("idgen: ulid timestamp out of range")
	}
	raw := make([]byte, 16)
	for i := 0; i < 6; i++ {
		raw[5-i] = byte(ms >> (8 * i))
	}
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", fmt.Errorf("idgen: ulid randomness: %w", err)
	}
	return encodeCrockford(raw), nil
}

// ULIDInfo 是 ULID 的解析结果。
type ULIDInfo struct {
	Timestamp time.Time
	Random    [10]byte
}

// ParseULID 解析并校验 26 位 ULID。
func ParseULID(s string) (ULIDInfo, error) {
	raw, err := decodeCrockford(s)
	if err != nil {
		return ULIDInfo{}, err
	}
	ms := int64(0)
	for i := 0; i < 6; i++ {
		ms = (ms << 8) | int64(raw[i])
	}
	var info ULIDInfo
	info.Timestamp = time.UnixMilli(ms).UTC()
	copy(info.Random[:], raw[6:])
	return info, nil
}

func encodeCrockford(raw []byte) string {
	n := new(big.Int).SetBytes(raw)
	base := big.NewInt(32)
	out := make([]byte, 26)
	mod := new(big.Int)
	for i := 25; i >= 0; i-- {
		n.DivMod(n, base, mod)
		out[i] = crockford[mod.Int64()]
	}
	return string(out)
}

func decodeCrockford(s string) ([]byte, error) {
	if len(s) != 26 {
		return nil, fmt.Errorf("idgen: ulid must be 26 characters")
	}
	n := new(big.Int)
	base := big.NewInt(32)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		index := strings.IndexByte(crockford, c)
		if index < 0 {
			switch c {
			case 'I', 'L':
				index = 1
			case 'O':
				index = 0
			default:
				return nil, fmt.Errorf("idgen: invalid ulid character %q", s[i])
			}
		}
		n.Mul(n, base)
		n.Add(n, big.NewInt(int64(index)))
	}
	if n.BitLen() > 128 {
		return nil, fmt.Errorf("idgen: ulid overflows 128 bits")
	}
	out := make([]byte, 16)
	n.FillBytes(out)
	return out, nil
}
