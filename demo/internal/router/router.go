package router

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/im"
	"gorm.io/gorm"

	"demo/internal/handler"
)

// Deps 路由装配依赖。
type Deps struct {
	Cfg *config.Config
	Log *slog.Logger
	DB  *gorm.DB
	IM  *im.Server
}

// Register 注册全局中间件与全部 HTTP 路由。
func Register(r *httpx.Router, deps Deps) {
	r.Use(
		middleware.Recovery(deps.Log),
		middleware.RequestID(deps.Log),
		middleware.AccessLog(deps.Log),
		middleware.CORS(deps.Cfg.HTTP.CORSAllowOrigins),
		middleware.Timeout(10*time.Second),
	)

	// 探活
	r.GET("/healthz", func(c *httpx.Ctx) error {
		return c.OK(map[string]string{"status": "ok", "app": deps.Cfg.App.Name})
	})

	// 静态资源（含 IM 聊天演示页 static/chat.html）
	if deps.Cfg.HTTP.StaticDir != "" {
		r.HandleFileServer("/", deps.Cfg.HTTP.StaticDir)
	}

	// IM WebSocket 端点
	if deps.Cfg.IM.Enabled && deps.IM != nil {
		r.HandleRaw(http.MethodGet, deps.Cfg.IM.Path, deps.IM.Handler())
	}

	api := r.Group("/api/v1")

	// 受 JWT 保护的路由示例：
	// authed := api.Group("", middleware.JWT(deps.Cfg.JWT.Secret))

	// ---- gen crud registration marker ----
	// order CRUD
	handler.NewOrderHandler(deps.DB).Register(api)

	// order CRUD

	// 用户 CRUD（示例）
	handler.NewUserHandler(deps.DB).Register(api)
}
