// Package jwt 是框架内置的 JWT 实现，兼容 golang-jwt/v5 的常用 Claims/HS256 API，
// 支持 HS256/HS384/HS512、RegisteredClaims、kid Header、issuer/audience/leeway 校验。
package jwt

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"
	"time"
)

// Claims 是 JWT 载荷必须实现的接口。
type Claims interface {
	GetExpirationTime() (*NumericDate, error)
	GetIssuedAt() (*NumericDate, error)
	GetNotBefore() (*NumericDate, error)
	GetIssuer() (string, error)
	GetSubject() (string, error)
	GetAudience() (ClaimStrings, error)
}

// NumericDate 是 JWT 的秒级时间戳。
type NumericDate struct{ time.Time }

// NewNumericDate 创建 NumericDate。
func NewNumericDate(t time.Time) *NumericDate { return &NumericDate{Time: t} }

// MarshalJSON 输出 Unix 秒。
func (d NumericDate) MarshalJSON() ([]byte, error) {
	return []byte(fmt.Sprintf("%d", d.Unix())), nil
}

// UnmarshalJSON 接受整数/浮点秒。
func (d *NumericDate) UnmarshalJSON(data []byte) error {
	var seconds float64
	if err := json.Unmarshal(data, &seconds); err != nil {
		return err
	}
	d.Time = time.Unix(int64(seconds), int64((seconds-float64(int64(seconds)))*1e9))
	return nil
}

// ClaimStrings 兼容 JWT aud 的单字符串或字符串数组。
type ClaimStrings []string

// UnmarshalJSON 接受 string 或 []string。
func (s *ClaimStrings) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = ClaimStrings{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*s = ClaimStrings(many)
	return nil
}

// MarshalJSON 始终输出数组。
func (s ClaimStrings) MarshalJSON() ([]byte, error) { return json.Marshal([]string(s)) }

// RegisteredClaims 是标准 JWT 声明。
type RegisteredClaims struct {
	Issuer    string       `json:"iss,omitempty"`
	Subject   string       `json:"sub,omitempty"`
	Audience  ClaimStrings `json:"aud,omitempty"`
	ExpiresAt *NumericDate `json:"exp,omitempty"`
	NotBefore *NumericDate `json:"nbf,omitempty"`
	IssuedAt  *NumericDate `json:"iat,omitempty"`
	ID        string       `json:"jti,omitempty"`
}

func (c RegisteredClaims) GetExpirationTime() (*NumericDate, error) { return c.ExpiresAt, nil }
func (c RegisteredClaims) GetIssuedAt() (*NumericDate, error)       { return c.IssuedAt, nil }
func (c RegisteredClaims) GetNotBefore() (*NumericDate, error)      { return c.NotBefore, nil }
func (c RegisteredClaims) GetIssuer() (string, error)               { return c.Issuer, nil }
func (c RegisteredClaims) GetSubject() (string, error)              { return c.Subject, nil }
func (c RegisteredClaims) GetAudience() (ClaimStrings, error)       { return c.Audience, nil }

// Keyfunc 根据 Token Header/Method 返回验签密钥。
type Keyfunc func(*Token) (any, error)

// SigningMethod 是签名算法。
type SigningMethod interface {
	Alg() string
	Sign(signingString string, key any) ([]byte, error)
	Verify(signingString string, signature []byte, key any) error
}

// SigningMethodHMAC 实现 HS256/HS384/HS512。
type SigningMethodHMAC struct {
	Name string
	Hash func() hash.Hash
}

// 预置 HMAC 算法。
var (
	SigningMethodHS256 = &SigningMethodHMAC{Name: "HS256", Hash: sha256.New}
	SigningMethodHS384 = &SigningMethodHMAC{Name: "HS384", Hash: sha512.New384}
	SigningMethodHS512 = &SigningMethodHMAC{Name: "HS512", Hash: sha512.New}
)

// Alg 返回算法名。
func (m *SigningMethodHMAC) Alg() string { return m.Name }

// Sign 计算 HMAC 签名。
func (m *SigningMethodHMAC) Sign(signingString string, key any) ([]byte, error) {
	secret, ok := key.([]byte)
	if !ok || len(secret) == 0 {
		return nil, errors.New("jwt: HMAC key must be non-empty []byte")
	}
	mac := hmac.New(m.Hash, secret)
	_, _ = mac.Write([]byte(signingString))
	return mac.Sum(nil), nil
}

// Verify 校验 HMAC 签名。
func (m *SigningMethodHMAC) Verify(signingString string, signature []byte, key any) error {
	expected, err := m.Sign(signingString, key)
	if err != nil {
		return err
	}
	if !hmac.Equal(expected, signature) {
		return errors.New("jwt: signature mismatch")
	}
	return nil
}

// Token 是解析/签发中的 JWT。
type Token struct {
	Raw       string
	Method    SigningMethod
	Header    map[string]any
	Claims    Claims
	Signature []byte
	Valid     bool
}

// NewWithClaims 创建待签 Token。
func NewWithClaims(method SigningMethod, claims Claims) *Token {
	header := map[string]any{"typ": "JWT"}
	if method != nil {
		header["alg"] = method.Alg()
	}
	return &Token{Method: method, Header: header, Claims: claims}
}

// SignedString 使用 key 签名并返回 JWT 字符串。
func (t *Token) SignedString(key any) (string, error) {
	if t == nil || t.Method == nil || t.Claims == nil {
		return "", errors.New("jwt: method and claims required")
	}
	header, err := json.Marshal(t.Header)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(t.Claims)
	if err != nil {
		return "", err
	}
	headerPart := base64.RawURLEncoding.EncodeToString(header)
	payloadPart := base64.RawURLEncoding.EncodeToString(payload)
	signingString := headerPart + "." + payloadPart
	signature, err := t.Method.Sign(signingString, key)
	if err != nil {
		return "", err
	}
	t.Raw = signingString + "." + base64.RawURLEncoding.EncodeToString(signature)
	t.Signature = signature
	t.Valid = true
	return t.Raw, nil
}

// ParserOption 配置解析校验。
type ParserOption func(*parserOptions)

type parserOptions struct {
	issuer   string
	audience string
	leeway   time.Duration
}

// WithIssuer 要求 iss 匹配。
func WithIssuer(issuer string) ParserOption { return func(o *parserOptions) { o.issuer = issuer } }

// WithAudience 要求 aud 包含指定值。
func WithAudience(audience string) ParserOption {
	return func(o *parserOptions) { o.audience = audience }
}

// WithLeeway 设置时钟误差容忍。
func WithLeeway(leeway time.Duration) ParserOption {
	return func(o *parserOptions) { o.leeway = leeway }
}

// ParseWithClaims 解析、验签并校验标准声明。
func ParseWithClaims(tokenString string, claims Claims, keyFunc Keyfunc, opts ...ParserOption) (*Token, error) {
	if strings.TrimSpace(tokenString) == "" || claims == nil || keyFunc == nil {
		return nil, errors.New("jwt: token, claims and keyfunc required")
	}
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, errors.New("jwt: token must have three parts")
	}
	headerBytes, err := decodeSegment(parts[0])
	if err != nil {
		return nil, fmt.Errorf("jwt: decode header: %w", err)
	}
	var header map[string]any
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("jwt: parse header: %w", err)
	}
	alg, _ := header["alg"].(string)
	method := signingMethod(alg)
	if method == nil {
		return nil, fmt.Errorf("jwt: unsupported alg %q", alg)
	}
	token := &Token{Raw: tokenString, Method: method, Header: header}
	key, err := keyFunc(token)
	if err != nil {
		return nil, err
	}
	signature, err := decodeSegment(parts[2])
	if err != nil {
		return nil, fmt.Errorf("jwt: decode signature: %w", err)
	}
	if err := method.Verify(parts[0]+"."+parts[1], signature, key); err != nil {
		return nil, err
	}
	payload, err := decodeSegment(parts[1])
	if err != nil {
		return nil, fmt.Errorf("jwt: decode payload: %w", err)
	}
	if err := json.Unmarshal(payload, claims); err != nil {
		return nil, fmt.Errorf("jwt: parse claims: %w", err)
	}
	token.Claims = claims
	if err := validateClaims(claims, opts...); err != nil {
		return nil, err
	}
	token.Signature = signature
	token.Valid = true
	return token, nil
}

func validateClaims(claims Claims, opts ...ParserOption) error {
	options := &parserOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(options)
		}
	}
	now := time.Now()
	if exp, err := claims.GetExpirationTime(); err != nil {
		return err
	} else if exp != nil && now.After(exp.Time.Add(options.leeway)) {
		return errors.New("jwt: token expired")
	}
	if nbf, err := claims.GetNotBefore(); err != nil {
		return err
	} else if nbf != nil && now.Add(options.leeway).Before(nbf.Time) {
		return errors.New("jwt: token not valid yet")
	}
	if iat, err := claims.GetIssuedAt(); err != nil {
		return err
	} else if iat != nil && now.Add(options.leeway).Before(iat.Time) {
		return errors.New("jwt: token issued in the future")
	}
	if options.issuer != "" {
		issuer, err := claims.GetIssuer()
		if err != nil || issuer != options.issuer {
			return errors.New("jwt: issuer mismatch")
		}
	}
	if options.audience != "" {
		audience, err := claims.GetAudience()
		if err != nil {
			return err
		}
		matched := false
		for _, value := range audience {
			if value == options.audience {
				matched = true
				break
			}
		}
		if !matched {
			return errors.New("jwt: audience mismatch")
		}
	}
	return nil
}

func signingMethod(alg string) SigningMethod {
	switch alg {
	case "HS256":
		return SigningMethodHS256
	case "HS384":
		return SigningMethodHS384
	case "HS512":
		return SigningMethodHS512
	default:
		return nil
	}
}

func decodeSegment(segment string) ([]byte, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(segment)
	if err == nil {
		return decoded, nil
	}
	return base64.URLEncoding.DecodeString(segment)
}
