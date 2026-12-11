// Package captcha 提供图形验证码的生成、存储与一次性校验。
//
// 验证码答案只保存在服务端存储（默认进程内，亦可用 Redis），
// 客户端仅拿到挑战 ID 与 PNG 图片；校验时答案与 ID 一起提交，
// 无论成功失败挑战都会被消费，避免暴力重试。
package captcha

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// 校验错误。调用方可用 errors.Is 区分过期与答案错误。
var (
	ErrExpired  = errors.New("captcha: challenge expired or unknown")
	ErrMismatch = errors.New("captcha: answer mismatch")
)

const (
	defaultAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	defaultTTL      = 5 * time.Minute
)

// Options 验证码管理器配置。零值字段使用默认值。
type Options struct {
	TTL        time.Duration // 有效期，默认 5m
	Length     int           // 字符数，默认 4，范围 3-10
	Width      int           // 图片宽，默认 180
	Height     int           // 图片高，默认 64
	CharScale  int           // 字符放大倍数，默认 6，范围 3-12
	Alphabet   string        // 字符集，默认去掉易混淆字符
	NoiseLines int           // 干扰线条数，默认 6
	NoiseDots  int           // 干扰点数，默认 120
	Store      Store         // 答案存储，默认进程内 MemoryStore

	// Generator 自定义随机答案生成，主要用于测试或特殊字符集；
	// 生成结果应全部包含在 Alphabet 中，否则使用占位图形渲染。
	Generator func(length int) (string, error)
}

// Manager 验证码生成与校验器，可并发使用。
type Manager struct {
	ttl        time.Duration
	length     int
	width      int
	height     int
	scale      int
	noiseLines int
	noiseDots  int
	store      Store
	generator  func(int) (string, error)
}

// Challenge 一次验证码挑战。答案只存在于服务端存储。
type Challenge struct {
	ID        string    `json:"captcha_id"`
	ImagePNG  []byte    `json:"-"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DataURL 返回可直接放入 <img src> 的 data URL。
func (c *Challenge) DataURL() string {
	return "data:image/png;base64," + c.Base64()
}

// Base64 返回 PNG 的 Base64 编码（不含 data URL 前缀）。
func (c *Challenge) Base64() string {
	if c == nil || len(c.ImagePNG) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(c.ImagePNG)
}

// New 创建验证码管理器，非法配置返回错误而不是静默降级。
func New(opts Options) (*Manager, error) {
	if opts.TTL <= 0 {
		opts.TTL = defaultTTL
	}
	if opts.TTL > time.Hour {
		return nil, fmt.Errorf("captcha: ttl must not exceed 1h")
	}
	if opts.Length <= 0 {
		opts.Length = 4
	}
	if opts.Length < 3 || opts.Length > 10 {
		return nil, fmt.Errorf("captcha: length must be 3-10")
	}
	if opts.Width <= 0 {
		opts.Width = 180
	}
	if opts.Height <= 0 {
		opts.Height = 64
	}
	if opts.CharScale <= 0 {
		opts.CharScale = 6
	}
	if opts.CharScale < 3 || opts.CharScale > 12 {
		return nil, fmt.Errorf("captcha: char scale must be 3-12")
	}
	if opts.NoiseLines < 0 || opts.NoiseDots < 0 {
		return nil, fmt.Errorf("captcha: noise counts must not be negative")
	}
	if opts.NoiseLines == 0 {
		opts.NoiseLines = 6
	}
	if opts.NoiseDots == 0 {
		opts.NoiseDots = 120
	}
	alphabet := opts.Alphabet
	if strings.TrimSpace(alphabet) == "" {
		alphabet = defaultAlphabet
	}
	runes, err := normalizeAlphabet(alphabet)
	if err != nil {
		return nil, err
	}
	if opts.Width < 60 || opts.Height < 30 {
		return nil, fmt.Errorf("captcha: image must be at least 60x30")
	}
	charW := 5 * opts.CharScale
	contentW := opts.Length*charW + (opts.Length-1)*6
	if contentW+16 > opts.Width {
		return nil, fmt.Errorf("captcha: width %d too small for %d chars at scale %d", opts.Width, opts.Length, opts.CharScale)
	}
	if 7*opts.CharScale+8 > opts.Height {
		return nil, fmt.Errorf("captcha: height %d too small for scale %d", opts.Height, opts.CharScale)
	}
	store := opts.Store
	if store == nil {
		store = NewMemoryStore(0)
	}
	gen := opts.Generator
	if gen == nil {
		gen = func(n int) (string, error) { return randomCode(n, runes) }
	}
	return &Manager{
		ttl:        opts.TTL,
		length:     opts.Length,
		width:      opts.Width,
		height:     opts.Height,
		scale:      opts.CharScale,
		noiseLines: opts.NoiseLines,
		noiseDots:  opts.NoiseDots,
		store:      store,
		generator:  gen,
	}, nil
}

// Generate 创建并保存一次挑战，返回带 PNG 图片的 Challenge。
func (m *Manager) Generate(ctx context.Context) (*Challenge, error) {
	code, err := m.generator(m.length)
	if err != nil {
		return nil, fmt.Errorf("captcha: generate code: %w", err)
	}
	code = normalizeAnswer(code)
	if code == "" {
		return nil, fmt.Errorf("captcha: empty generated code")
	}
	if len([]rune(code)) != m.length {
		return nil, fmt.Errorf("captcha: generator returned %d characters, want %d", len([]rune(code)), m.length)
	}
	// 先渲染再入库，避免渲染失败留下孤儿挑战。
	img, err := m.render(code)
	if err != nil {
		return nil, fmt.Errorf("captcha: render: %w", err)
	}
	id := uuid.NewString()
	if err := m.store.Set(ctx, id, code, m.ttl); err != nil {
		return nil, fmt.Errorf("captcha: store challenge: %w", err)
	}
	return &Challenge{ID: id, ImagePNG: img, ExpiresAt: time.Now().Add(m.ttl)}, nil
}

// Verify 校验答案并消费挑战。大小写不敏感，忽略空白字符。
// 无论成功与否，同一挑战只能使用一次。
func (m *Manager) Verify(ctx context.Context, id, answer string) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return ErrExpired
	}
	stored, ok, err := m.store.Take(ctx, id)
	if err != nil {
		return fmt.Errorf("captcha: take challenge: %w", err)
	}
	if !ok {
		return ErrExpired
	}
	if subtle.ConstantTimeCompare([]byte(normalizeAnswer(stored)), []byte(normalizeAnswer(answer))) != 1 {
		return ErrMismatch
	}
	return nil
}

// HTTPChallenge 是 HTTP 端点的响应 data。
type HTTPChallenge struct {
	CaptchaID string `json:"captcha_id"`
	Image     string `json:"image"`
	ExpiresIn int    `json:"expires_in"`
}

// Handler 返回生成验证码的 httpx 处理器，响应统一 JSON 包装。
func (m *Manager) Handler() httpx.HandlerFunc {
	return func(c *httpx.Ctx) error {
		ch, err := m.Generate(c.R.Context())
		if err != nil {
			return errorsx.Wrap(err, errorsx.CodeInternal, "captcha unavailable")
		}
		c.W.Header().Set("Cache-Control", "no-store")
		return c.OK(HTTPChallenge{
			CaptchaID: ch.ID,
			Image:     ch.DataURL(),
			ExpiresIn: int(m.ttl.Seconds()),
		})
	}
}

// VerifyHTTP 校验验证码并把失败映射为统一业务错误，便于登录处理器直接调用。
func (m *Manager) VerifyHTTP(c *httpx.Ctx, id, answer string) error {
	err := m.Verify(c.R.Context(), id, answer)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrExpired):
		return errorsx.New(errorsx.CodeValidation, "captcha expired")
	case errors.Is(err, ErrMismatch):
		return errorsx.New(errorsx.CodeValidation, "invalid captcha")
	default:
		return errorsx.Wrap(err, errorsx.CodeInternal, "captcha verify failed")
	}
}

// normalizeAnswer 去掉所有空白并转大写，使用户输入更宽容。
func normalizeAnswer(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

func normalizeAlphabet(s string) ([]rune, error) {
	seen := map[rune]bool{}
	var out []rune
	for _, r := range strings.ToUpper(s) {
		if unicode.IsSpace(r) {
			continue
		}
		if seen[r] {
			continue
		}
		if _, ok := glyphs[r]; !ok {
			return nil, fmt.Errorf("captcha: unsupported alphabet character %q", r)
		}
		seen[r] = true
		out = append(out, r)
	}
	if len(out) < 8 {
		return nil, fmt.Errorf("captcha: alphabet must contain at least 8 distinct characters")
	}
	return out, nil
}

// randomCode 使用 crypto/rand 无偏采样，避免可预测的验证码。
func randomCode(length int, alphabet []rune) (string, error) {
	out := make([]rune, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}
