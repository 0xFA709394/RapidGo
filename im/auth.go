package im

import (
	"context"
	"strings"

	"github.com/rapidgo/rapidgo/jwt"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// JWTAuthenticator 内置 JWT 鉴权器：解析 HS256 token（与 httpx/middleware.JWT
// 同一套 Claims 约定，uid 为用户 ID），实现 Authenticator 接口。
// token 模式下一行接入：
//
//	im.NewServer(cfg, bus, log, im.WithAuthenticator(im.JWTAuthenticator(secret)))
func JWTAuthenticator(secret string) Authenticator {
	key := []byte(secret)
	return AuthenticatorFunc(func(ctx context.Context, token string) (string, error) {
		claims := &struct {
			UserID string `json:"uid"`
			jwt.RegisteredClaims
		}{}
		parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, errorsx.New(errorsx.CodeUnauthorized, "unexpected signing method")
			}
			return key, nil
		})
		if err != nil || !parsed.Valid {
			return "", errorsx.New(errorsx.CodeUnauthorized, "invalid token")
		}
		if claims.UserID == "" {
			return "", errorsx.New(errorsx.CodeUnauthorized, "token without uid")
		}
		return claims.UserID, nil
	})
}

// RegisterAdminRoutes 注册 IM 管理端点（只读，建议挂在受保护的路由组下）：
//
//	GET {prefix}/rooms/{room}/members  房间在线用户列表
//	GET {prefix}/online                全局在线连接数
func (s *Server) RegisterAdminRoutes(r *httpx.Router, prefix string) {
	if prefix == "" {
		prefix = "/im"
	}
	prefix = strings.TrimSuffix(prefix, "/")
	r.GET(prefix+"/rooms/{room}/members", func(c *httpx.Ctx) error {
		room := c.Param("room")
		return c.OK(map[string]any{
			"room":   room,
			"users":  s.hub.RoomUsers(room),
			"conns":  s.hub.RoomCount(room),
			"online": s.hub.OnlineCount(),
		})
	})
	r.GET(prefix+"/online", func(c *httpx.Ctx) error {
		return c.OK(map[string]any{
			"conns": s.hub.OnlineCount(),
			"node":  s.nodeID,
		})
	})
}
