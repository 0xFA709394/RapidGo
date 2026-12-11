package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

// ErrInvalidTOTP 表示动态验证码不匹配。
var ErrInvalidTOTP = errors.New("auth: invalid TOTP code")

// ErrTOTPReplay 表示同一时间窗口的动态码已被使用。
var ErrTOTPReplay = errors.New("auth: TOTP code already used")

// TOTPOptions 配置动态码、时间窗和 provisioning URL。默认 6 位、30 秒、前后 1 个周期。
type TOTPOptions struct {
	Digits      int
	Period      time.Duration
	Skew        int
	Issuer      string
	AccountName string
}

// NewTOTPSecret 生成 160 位 Base32 TOTP 密钥。
func NewTOTPSecret() (string, error) {
	buffer := make([]byte, 20)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("auth: generate TOTP secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buffer), nil
}

// GenerateTOTP 按 RFC 6238 生成指定时间的动态验证码。
func GenerateTOTP(secret string, at time.Time, opts TOTPOptions) (string, error) {
	opts = normalizeTOTPOptions(opts)
	if opts.Digits != 6 && opts.Digits != 8 {
		return "", errors.New("auth: TOTP digits must be 6 or 8")
	}
	counter := at.Unix() / int64(opts.Period/time.Second)
	return generateTOTPCounter(secret, uint64(counter), opts.Digits)
}

// VerifyTOTP 常量时间校验当前及前后 Skew 个周期的动态码。
func VerifyTOTP(secret, code string, at time.Time, opts TOTPOptions) error {
	_, err := verifyTOTPCounter(secret, code, at, opts)
	return err
}

func verifyTOTPCounter(secret, code string, at time.Time, opts TOTPOptions) (int64, error) {
	opts = normalizeTOTPOptions(opts)
	if len(code) != opts.Digits {
		return 0, ErrInvalidTOTP
	}
	if opts.Digits != 6 && opts.Digits != 8 {
		return 0, errors.New("auth: TOTP digits must be 6 or 8")
	}
	counter := at.Unix() / int64(opts.Period/time.Second)
	matchedCounter := int64(-1)
	for offset := -opts.Skew; offset <= opts.Skew; offset++ {
		candidateCounter := counter + int64(offset)
		if candidateCounter < 0 {
			continue
		}
		expected, err := generateTOTPCounter(secret, uint64(candidateCounter), opts.Digits)
		if err != nil {
			return 0, err
		}
		if subtle.ConstantTimeCompare([]byte(expected), []byte(code)) == 1 && matchedCounter < 0 {
			matchedCounter = candidateCounter
		}
	}
	if matchedCounter < 0 {
		return 0, ErrInvalidTOTP
	}
	return matchedCounter, nil
}

// TOTPGuard 使用 Redis 防止同一时间窗口的动态码重放。
type TOTPGuard struct {
	client  *redisx.Client
	prefix  string
	metrics *metrics.Metrics
}

// NewTOTPGuard 创建 TOTP 重放守卫，默认前缀 rapidgo:totp:used:。
func NewTOTPGuard(client *redisx.Client, prefix string) (*TOTPGuard, error) {
	if client == nil {
		return nil, errors.New("auth: nil TOTP guard client")
	}
	if prefix == "" {
		prefix = "rapidgo:totp:used:"
	}
	return &TOTPGuard{client: client, prefix: prefix}, nil
}

// WithMetrics 绑定 TOTP 指标。
func (g *TOTPGuard) WithMetrics(m *metrics.Metrics) *TOTPGuard {
	g.metrics = m
	return g
}

// Verify 校验动态码并标记已使用；同一用户/时间步再次使用返回 ErrTOTPReplay。
func (g *TOTPGuard) Verify(ctx context.Context, userID, secret, code string, at time.Time, opts TOTPOptions) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	opts = normalizeTOTPOptions(opts)
	counter, err := verifyTOTPCounter(secret, code, at, opts)
	if err != nil {
		return err
	}
	ttl := opts.Period * time.Duration(2*opts.Skew+2)
	ok, err := g.client.SetNX(ctx, g.key(userID, counter), "1", ttl).Result()
	if err != nil {
		return fmt.Errorf("auth: record TOTP use: %w", err)
	}
	if !ok {
		g.metrics.RecordAuthEvent("totp_replay")
		return ErrTOTPReplay
	}
	g.metrics.RecordAuthEvent("totp_verified")
	return nil
}

func (g *TOTPGuard) key(userID string, counter int64) string {
	digest := sha256.Sum256([]byte(userID))
	return g.prefix + hex.EncodeToString(digest[:]) + ":" + strconv.FormatInt(counter, 10)
}

// TOTPProvisioningURL 生成可被主流认证器识别的 otpauth URI。
func TOTPProvisioningURL(secret string, opts TOTPOptions) (string, error) {
	opts = normalizeTOTPOptions(opts)
	if opts.Issuer == "" || opts.AccountName == "" {
		return "", errors.New("auth: TOTP issuer and account required")
	}
	if opts.Digits != 6 && opts.Digits != 8 {
		return "", errors.New("auth: TOTP digits must be 6 or 8")
	}
	query := url.Values{}
	query.Set("secret", strings.ToUpper(secret))
	query.Set("issuer", opts.Issuer)
	query.Set("digits", strconv.Itoa(opts.Digits))
	query.Set("period", strconv.FormatInt(int64(opts.Period/time.Second), 10))
	query.Set("algorithm", "SHA1")
	return "otpauth://totp/" + url.PathEscape(opts.Issuer+":"+opts.AccountName) + "?" + query.Encode(), nil
}

func normalizeTOTPOptions(opts TOTPOptions) TOTPOptions {
	if opts.Digits == 0 {
		opts.Digits = 6
	}
	if opts.Period <= 0 {
		opts.Period = 30 * time.Second
	}
	if opts.Skew < 0 {
		opts.Skew = 0
	}
	if opts.Skew > 2 {
		opts.Skew = 2
	}
	return opts
}

func generateTOTPCounter(secret string, counter uint64, digits int) (string, error) {
	normalized := strings.NewReplacer(" ", "", "-", "").Replace(strings.ToUpper(secret))
	decoder := base32.StdEncoding.WithPadding(base32.NoPadding)
	key, err := decoder.DecodeString(normalized)
	if err != nil {
		return "", fmt.Errorf("auth: invalid TOTP secret: %w", err)
	}
	var counterBytes [8]byte
	binary.BigEndian.PutUint64(counterBytes[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counterBytes[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 0x0F
	value := (uint32(digest[offset])&0x7F)<<24 |
		uint32(digest[offset+1])<<16 |
		uint32(digest[offset+2])<<8 |
		uint32(digest[offset+3])
	modulus := uint32(1)
	for i := 0; i < digits; i++ {
		modulus *= 10
	}
	return fmt.Sprintf("%0*d", digits, value%modulus), nil
}
