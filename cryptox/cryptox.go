// Package cryptox 提供 AES-256-GCM 认证加密与可轮换密钥环，
// 用于手机号、身份证、地址等敏感字段的落库加密。
package cryptox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const (
	// KeySize AES-256 密钥长度。
	KeySize = 32
	// NonceSize GCM nonce 长度。
	NonceSize    = 12
	tokenVersion = "v1"
)

var (
	// ErrInvalidKey 表示密钥长度或格式非法。
	ErrInvalidKey = errors.New("cryptox: invalid key")
	// ErrInvalidToken 表示密文格式非法。
	ErrInvalidToken = errors.New("cryptox: invalid token")
	// ErrUnknownKey 表示密文使用的 key ID 不在密钥环中。
	ErrUnknownKey = errors.New("cryptox: unknown key")
	// ErrDecrypt 表示认证解密失败（密钥错误、AAD 不匹配或密文被篡改）。
	ErrDecrypt = errors.New("cryptox: decrypt failed")
)

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)

// GenerateKey 生成随机 AES-256 密钥。
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("cryptox: generate key: %w", err)
	}
	return key, nil
}

// KeyFromBase64 解析 32 字节密钥，兼容标准/URL-safe 与有无 padding。
func KeyFromBase64(encoded string) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	for _, encoding := range encodings {
		key, err := encoding.DecodeString(encoded)
		if err == nil && len(key) == KeySize {
			return key, nil
		}
	}
	return nil, fmt.Errorf("%w: expected base64-encoded %d bytes", ErrInvalidKey, KeySize)
}

// KeyFromHex 解析 64 位十六进制密钥。
func KeyFromHex(encoded string) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(key) != KeySize {
		return nil, fmt.Errorf("%w: expected 64 hex characters", ErrInvalidKey)
	}
	return key, nil
}

// Cipher 是单密钥加解密器。
type Cipher struct {
	key []byte
}

// NewCipher 创建 AES-256-GCM 加解密器。
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: key must be %d bytes", ErrInvalidKey, KeySize)
	}
	return &Cipher{key: append([]byte(nil), key...)}, nil
}

// Encrypt 加密字节并返回 v1:base64url(nonce+ciphertext) 格式的字符串。
func (c *Cipher) Encrypt(plaintext []byte) (string, error) {
	return c.encrypt(plaintext, nil)
}

// EncryptWithAAD 使用附加认证数据加密。
func (c *Cipher) EncryptWithAAD(plaintext, aad []byte) (string, error) {
	return c.encrypt(plaintext, aad)
}

func (c *Cipher) encrypt(plaintext, aad []byte) (string, error) {
	aead, err := c.aead()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("cryptox: nonce: %w", err)
	}
	sealed := aead.Seal(nil, nonce, plaintext, aad)
	raw := append(nonce, sealed...)
	return tokenVersion + ":" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// EncryptString 加密字符串。
func (c *Cipher) EncryptString(plaintext string) (string, error) {
	return c.Encrypt([]byte(plaintext))
}

// Decrypt 解密 Encrypt 产生的密文。
func (c *Cipher) Decrypt(token string) ([]byte, error) {
	return c.decrypt(token, nil)
}

// DecryptWithAAD 使用相同 AAD 解密。
func (c *Cipher) DecryptWithAAD(token string, aad []byte) ([]byte, error) {
	return c.decrypt(token, aad)
}

func (c *Cipher) decrypt(token string, aad []byte) ([]byte, error) {
	parts := strings.Split(token, ":")
	if len(parts) != 2 || parts[0] != tokenVersion {
		return nil, ErrInvalidToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(raw) < NonceSize {
		return nil, ErrInvalidToken
	}
	aead, err := c.aead()
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, raw[:NonceSize], raw[NonceSize:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// DecryptString 解密为字符串。
func (c *Cipher) DecryptString(token string) (string, error) {
	plaintext, err := c.Decrypt(token)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func (c *Cipher) aead() (cipher.AEAD, error) {
	if c == nil || len(c.key) != KeySize {
		return nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, fmt.Errorf("cryptox: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cryptox: gcm: %w", err)
	}
	return aead, nil
}

// Keyring 支持多密钥轮换：新数据使用 primary key，旧数据按 token 中的 key ID 解密。
type Keyring struct {
	mu      sync.RWMutex
	primary string
	keys    map[string][]byte
}

// NewKeyring 创建密钥环。primaryID 必须存在于 keys 中，key ID 仅允许字母数字和 ._-。
func NewKeyring(primaryID string, keys map[string][]byte) (*Keyring, error) {
	if !keyIDPattern.MatchString(primaryID) {
		return nil, fmt.Errorf("%w: invalid primary key id %q", ErrInvalidKey, primaryID)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: at least one key required", ErrInvalidKey)
	}
	copied := make(map[string][]byte, len(keys))
	for id, key := range keys {
		if !keyIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%w: invalid key id %q", ErrInvalidKey, id)
		}
		if len(key) != KeySize {
			return nil, fmt.Errorf("%w: key %q must be %d bytes", ErrInvalidKey, id, KeySize)
		}
		copied[id] = append([]byte(nil), key...)
	}
	if _, ok := copied[primaryID]; !ok {
		return nil, fmt.Errorf("%w: primary key %q missing", ErrInvalidKey, primaryID)
	}
	return &Keyring{primary: primaryID, keys: copied}, nil
}

// NewKeyringFromBase64 从 base64 密钥映射创建密钥环。
func NewKeyringFromBase64(primaryID string, keys map[string]string) (*Keyring, error) {
	decoded := make(map[string][]byte, len(keys))
	for id, encoded := range keys {
		key, err := KeyFromBase64(encoded)
		if err != nil {
			return nil, err
		}
		decoded[id] = key
	}
	return NewKeyring(primaryID, decoded)
}

// PrimaryID 返回当前加密所用 key ID。
func (k *Keyring) PrimaryID() string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.primary
}

// KeyIDs 返回按字典序排列的 key ID。
func (k *Keyring) KeyIDs() []string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	ids := make([]string, 0, len(k.keys))
	for id := range k.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// AddKey 添加新密钥；makePrimary 为 true 时后续加密使用它。重复 ID 返回错误。
func (k *Keyring) AddKey(id string, key []byte, makePrimary bool) error {
	if !keyIDPattern.MatchString(id) {
		return fmt.Errorf("%w: invalid key id %q", ErrInvalidKey, id)
	}
	if len(key) != KeySize {
		return fmt.Errorf("%w: key must be %d bytes", ErrInvalidKey, KeySize)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, exists := k.keys[id]; exists {
		return fmt.Errorf("%w: key %q already exists", ErrInvalidKey, id)
	}
	k.keys[id] = append([]byte(nil), key...)
	if makePrimary {
		k.primary = id
	}
	return nil
}

// SetPrimary 切换当前加密密钥；key 必须已存在。
func (k *Keyring) SetPrimary(id string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.keys[id]; !ok {
		return ErrUnknownKey
	}
	k.primary = id
	return nil
}

// RemoveKey 删除旧密钥；不能删除当前 primary。
func (k *Keyring) RemoveKey(id string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if id == k.primary {
		return fmt.Errorf("%w: cannot remove primary key %q", ErrInvalidKey, id)
	}
	if _, ok := k.keys[id]; !ok {
		return ErrUnknownKey
	}
	delete(k.keys, id)
	return nil
}

// Encrypt 使用当前 primary key 加密。
func (k *Keyring) Encrypt(plaintext []byte) (string, error) {
	return k.encrypt(plaintext, nil)
}

// EncryptWithAAD 使用附加认证数据加密，适合绑定用户/租户/字段名。
func (k *Keyring) EncryptWithAAD(plaintext, aad []byte) (string, error) {
	return k.encrypt(plaintext, aad)
}

func (k *Keyring) encrypt(plaintext, aad []byte) (string, error) {
	k.mu.RLock()
	primary := k.primary
	key := append([]byte(nil), k.keys[primary]...)
	k.mu.RUnlock()
	cipher, err := NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.aead()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("cryptox: nonce: %w", err)
	}
	sealed := aead.Seal(nil, nonce, plaintext, aad)
	raw := append(nonce, sealed...)
	return tokenVersion + ":" + primary + ":" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// Decrypt 按 token 中的 key ID 解密。
func (k *Keyring) Decrypt(token string) ([]byte, error) {
	return k.decrypt(token, nil)
}

// DecryptWithAAD 使用相同 AAD 解密。
func (k *Keyring) DecryptWithAAD(token string, aad []byte) ([]byte, error) {
	return k.decrypt(token, aad)
}

func (k *Keyring) decrypt(token string, aad []byte) ([]byte, error) {
	parts := strings.Split(token, ":")
	if len(parts) != 3 || parts[0] != tokenVersion {
		return nil, ErrInvalidToken
	}
	k.mu.RLock()
	key, ok := k.keys[parts[1]]
	k.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKey, parts[1])
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(raw) < NonceSize {
		return nil, ErrInvalidToken
	}
	cipher, err := NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.aead()
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, raw[:NonceSize], raw[NonceSize:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// EncryptString 加密字符串。
func (k *Keyring) EncryptString(plaintext string) (string, error) {
	return k.Encrypt([]byte(plaintext))
}

// DecryptString 解密字符串。
func (k *Keyring) DecryptString(token string) (string, error) {
	plaintext, err := k.Decrypt(token)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// EncryptJSON 序列化并加密。
func (k *Keyring) EncryptJSON(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("cryptox: marshal: %w", err)
	}
	return k.Encrypt(data)
}

// DecryptJSON 解密并反序列化。
func (k *Keyring) DecryptJSON(token string, value any) error {
	data, err := k.Decrypt(token)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("cryptox: unmarshal: %w", err)
	}
	return nil
}
