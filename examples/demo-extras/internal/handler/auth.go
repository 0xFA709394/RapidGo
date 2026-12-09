package handler

import (
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

var demoAdminPasswordHash = func() string {
	hash, err := auth.HashPassword("admin123")
	if err != nil {
		panic(err)
	}
	return hash
}()

// AuthHandler 登录与身份信息（演示用固定账号，生产环境接真实用户体系）。
type AuthHandler struct {
	cfg config.JWT
}

// NewAuthHandler 创建处理器。
func NewAuthHandler(cfg config.JWT) *AuthHandler {
	return &AuthHandler{cfg: cfg}
}

// RegisterLogin 注册公开路由（登录端点）。
func (h *AuthHandler) RegisterLogin(g *httpx.Group) {
	g.POST("/login", h.Login)
}

// RegisterProtected 注册受保护路由（需 Bearer token）。
func (h *AuthHandler) RegisterProtected(g *httpx.Group) {
	g.GET("/me", h.Me)
}

type loginReq struct {
	Username string `json:"username" validate:"required"`
	Password string `json:"password" validate:"required"`
}

// Login 登录并签发 JWT。
func (h *AuthHandler) Login(c *httpx.Ctx) error {
	var req loginReq
	if err := c.Bind(&req); err != nil {
		return err
	}
	// 演示账号；生产环境替换为数据库校验（建议 bcrypt 存储密码）
	passwordErr := auth.ComparePassword(demoAdminPasswordHash, req.Password)
	if req.Username != "admin" || passwordErr != nil {
		return errorsx.New(errorsx.CodeUnauthorized, "invalid credentials")
	}
	token, err := middleware.SignToken(h.cfg.Secret, h.cfg.Issuer, req.Username, h.cfg.TTL)
	if err != nil {
		return errorsx.Wrap(err, errorsx.CodeInternal, "sign token failed")
	}
	return c.OK(map[string]any{
		"token":      token,
		"token_type": "Bearer",
		"expires_in": int(h.cfg.TTL.Seconds()),
	})
}

// Me 返回当前登录用户（受保护路由示例）。
func (h *AuthHandler) Me(c *httpx.Ctx) error {
	claims := middleware.ClaimsFrom(c.R.Context())
	return c.OK(map[string]any{
		"user_id":  claims.UserID,
		"issuer":   claims.Issuer,
		"login_at": claims.IssuedAt.Time.Format(time.RFC3339),
	})
}
