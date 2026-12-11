// Package auth 提供 HTTP/gRPC 共用的 JWT 标准身份、请求主体与角色权限校验。
package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/jwt"
	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/errorsx"
)

// Wildcard 在角色或权限列表中表示拥有全部对应能力。
const Wildcard = "*"

// Claims 是框架标准 JWT Claims。
type Claims struct {
	UserID      string   `json:"uid"`
	TenantID    string   `json:"tenant_id,omitempty"`
	Roles       []string `json:"roles,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	jwt.RegisteredClaims
}

// Principal 返回用于授权的当前请求主体。
func (c *Claims) Principal() Principal {
	userID := c.UserID
	if strings.TrimSpace(userID) == "" {
		userID = c.Subject
	}
	return Principal{UserID: userID, TenantID: c.TenantID, Roles: c.Roles, Permissions: c.Permissions}
}

// Principal 是认证后的请求主体。
type Principal struct {
	UserID      string
	TenantID    string
	Roles       []string
	Permissions []string
}

// PrincipalProvider 允许自定义 JWT Claims 向统一授权中间件提供身份。
type PrincipalProvider interface {
	Principal() Principal
}

type principalContextKey struct{}

// WithPrincipal 将认证主体写入 context。
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFrom 从 context 读取认证主体。
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// UserIDFrom 返回当前用户 ID；未认证时返回空字符串。
func UserIDFrom(ctx context.Context) string {
	p, _ := PrincipalFrom(ctx)
	return p.UserID
}

// Requirement 描述访问所需的权限。Roles 中任一匹配即可，Permissions 必须全部匹配，
// AnyPermissions 至少匹配一项；各组之间为 AND 关系。空 Requirement 只要求已认证。
type Requirement struct {
	Roles          []string
	Permissions    []string
	AnyPermissions []string
}

// Check 校验当前主体是否满足访问要求。未认证返回 CodeUnauthorized，权限不足返回 CodeForbidden。
func Check(ctx context.Context, req Requirement) error {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return errorsx.New(errorsx.CodeUnauthorized, "unauthorized")
	}
	if len(req.Roles) > 0 && !containsAny(p.Roles, req.Roles) {
		return errorsx.New(errorsx.CodeForbidden, "forbidden")
	}
	if !containsAll(p.Permissions, req.Permissions) {
		return errorsx.New(errorsx.CodeForbidden, "forbidden")
	}
	if len(req.AnyPermissions) > 0 && !containsAny(p.Permissions, req.AnyPermissions) {
		return errorsx.New(errorsx.CodeForbidden, "forbidden")
	}
	return nil
}

func containsAny(granted, required []string) bool {
	for _, want := range required {
		for _, got := range granted {
			if got == Wildcard || got == want {
				return true
			}
		}
	}
	return false
}

func containsAll(granted, required []string) bool {
	for _, want := range required {
		if !containsAny(granted, []string{want}) {
			return false
		}
	}
	return true
}

// SignToken 使用 HS256 签发任意 jwt.Claims，可传入标准 Claims 或业务自定义 Claims。
// secret 为空或仅包含空白字符时返回错误，避免生成可伪造 Token。
func SignToken(secret string, claims jwt.Claims) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", errors.New("auth: JWT secret required")
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
}

// NewClaims 创建带标准签发时间、过期时间和主体字段的 Claims。
func NewClaims(issuer, userID string, roles, permissions []string, ttl time.Duration) *Claims {
	now := time.Now()
	return &Claims{
		UserID:      userID,
		Roles:       roles,
		Permissions: permissions,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Issuer:    issuer,
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
}

// NewTenantClaims 创建带租户 ID 的标准 Claims，保持 NewClaims 单租户行为不变。
func NewTenantClaims(issuer, tenantID, userID string, roles, permissions []string, ttl time.Duration) *Claims {
	claims := NewClaims(issuer, userID, roles, permissions, ttl)
	claims.TenantID = tenantID
	return claims
}

// TenantIDFrom 返回当前租户 ID；未认证或单租户请求返回空字符串。
func TenantIDFrom(ctx context.Context) string {
	principal, _ := PrincipalFrom(ctx)
	return principal.TenantID
}

// TokenOptions 配置可选的 JWT 发行方、目标受众和时钟误差校验。
type TokenOptions struct {
	Issuer   string
	Audience string
	Leeway   time.Duration
}

// NewClaimsWithAudience 创建带目标受众的标准 Claims。
func NewClaimsWithAudience(issuer, audience, userID string, roles, permissions []string, ttl time.Duration) *Claims {
	claims := NewClaims(issuer, userID, roles, permissions, ttl)
	claims.Audience = jwt.ClaimStrings{audience}
	return claims
}

// ParseToken 校验 HS 系列 JWT 并返回标准 Claims。
func ParseToken(secret, token string) (*Claims, error) {
	return ParseTokenWithOptions(secret, token, TokenOptions{})
}

// ParseTokenWithOptions 在签名校验基础上验证 Issuer、Audience 和 Leeway，空值保持兼容。
func ParseTokenWithOptions(secret, token string, opts TokenOptions) (*Claims, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, errorsx.New(errorsx.CodeUnauthorized, "JWT secret required")
	}
	return parseTokenWithKeyFunc(token, opts, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errorsx.New(errorsx.CodeUnauthorized, "unexpected signing method")
		}
		return []byte(secret), nil
	})
}

func parseTokenWithKeyFunc(token string, opts TokenOptions, keyFunc jwt.Keyfunc) (*Claims, error) {
	claims := &Claims{}
	var parserOptions []jwt.ParserOption
	if opts.Issuer != "" {
		parserOptions = append(parserOptions, jwt.WithIssuer(opts.Issuer))
	}
	if opts.Audience != "" {
		parserOptions = append(parserOptions, jwt.WithAudience(opts.Audience))
	}
	if opts.Leeway > 0 {
		parserOptions = append(parserOptions, jwt.WithLeeway(opts.Leeway))
	}
	parsed, err := jwt.ParseWithClaims(token, claims, keyFunc, parserOptions...)
	if err != nil || !parsed.Valid {
		return nil, errorsx.New(errorsx.CodeUnauthorized, "invalid token")
	}
	if strings.TrimSpace(claims.UserID) == "" {
		claims.UserID = claims.Subject
	}
	if strings.TrimSpace(claims.UserID) == "" {
		return nil, errorsx.New(errorsx.CodeUnauthorized, "token subject required")
	}
	return claims, nil
}
