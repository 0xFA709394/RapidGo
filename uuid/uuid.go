// Package uuid 是框架内置的 UUID v4/v5 实现，替代 github.com/rapidgo/rapidgo/uuid 的常用 API。
package uuid

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// UUID 是 16 字节 UUID。
type UUID [16]byte

// Nil 是零 UUID。
var Nil UUID

// New 生成随机 UUID v4。
func New() UUID {
	var id UUID
	if _, err := rand.Read(id[:]); err != nil {
		panic("uuid: crypto/rand failed: " + err.Error())
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id
}

// NewString 生成 UUID v4 字符串。
func NewString() string { return New().String() }

// String 返回标准 8-4-4-4-12 小写形式。
func (u UUID) String() string {
	var buf [36]byte
	hex.Encode(buf[0:8], u[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], u[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], u[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], u[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], u[10:16])
	return string(buf[:])
}

// Parse 解析标准 UUID 字符串（支持带/不带连字符与 urn:uuid: 前缀）。
func Parse(value string) (UUID, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(strings.ToLower(value), "urn:uuid:")
	value = strings.ReplaceAll(value, "-", "")
	if len(value) != 32 {
		return Nil, errors.New("uuid: invalid length")
	}
	var id UUID
	if _, err := hex.Decode(id[:], []byte(value)); err != nil {
		return Nil, errors.New("uuid: invalid hex")
	}
	return id, nil
}

// MustParse 解析失败时 panic。
func MustParse(value string) UUID {
	id, err := Parse(value)
	if err != nil {
		panic(err)
	}
	return id
}

// IsNil 判断零 UUID。
func (u UUID) IsNil() bool { return u == Nil }

// Version 返回 UUID 版本。
func (u UUID) Version() byte { return u[6] >> 4 }

// NewMD5 生成基于 name 的 UUID v3（MD5）。
func NewMD5(space UUID, name string) UUID {
	hash := md5.Sum(append(space[:], []byte(name)...))
	var id UUID
	copy(id[:], hash[:])
	id[6] = (id[6] & 0x0f) | 0x30
	id[8] = (id[8] & 0x3f) | 0x80
	return id
}

// MarshalText 实现 encoding.TextMarshaler。
func (u UUID) MarshalText() ([]byte, error) { return []byte(u.String()), nil }

// UnmarshalText 实现 encoding.TextUnmarshaler。
func (u *UUID) UnmarshalText(data []byte) error {
	parsed, err := Parse(string(data))
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

// Scan 实现 database/sql.Scanner。
func (u *UUID) Scan(value any) error {
	switch typed := value.(type) {
	case nil:
		*u = Nil
		return nil
	case string:
		return u.UnmarshalText([]byte(typed))
	case []byte:
		return u.UnmarshalText(typed)
	default:
		return fmt.Errorf("uuid: cannot scan %T", value)
	}
}

// Value 实现 database/sql/driver.Valuer。
func (u UUID) Value() (any, error) { return u.String(), nil }
