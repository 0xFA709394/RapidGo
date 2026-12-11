package router

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/im"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/openapi"
	"gorm.io/gorm"

	"demo/internal/handler"
)

// Deps 路由装配依赖。
type Deps struct {
	Cfg     *config.Config
	Log     *slog.Logger
	DB      *gorm.DB
	IM      *im.Server
	Health  *health.Registry
	Metrics *metrics.Metrics
}

// Register 注册全局中间件与全部 HTTP 路由。
func Register(r *httpx.Router, deps Deps) {
	r.Use(
		middleware.Recovery(deps.Log),
		middleware.RequestID(deps.Log),
		middleware.AccessLogWithOptions(deps.Log, middleware.AccessLogOptions{
			TrustProxy: deps.Cfg.HTTP.AccessLogTrustProxy,
		}),
		middleware.CORSWithOptions(middleware.CORSOptions{
			AllowOrigins: deps.Cfg.HTTP.CORSAllowOrigins,
		}),
		middleware.SecurityHeaders(),
		middleware.Timeout(10*time.Second),
		middleware.Metrics(deps.Metrics),
	)

	// liveness 探针：进程存活即 200
	r.HandleRaw(http.MethodGet, "/healthz", deps.Health.LiveHandler())
	// readiness 探针：聚合依赖探活（db 等），失败返回 503
	r.HandleRaw(http.MethodGet, "/readyz", deps.Health.ReadyHandler())

	// pprof（仅排查用，生产建议内网隔离）
	if deps.Cfg.HTTP.PprofEnabled {
		httpx.RegisterPprof(r, "/debug/pprof")
	}

	// 静态资源（含 IM 聊天演示页 static/chat.html）
	if deps.Cfg.HTTP.StaticDir != "" {
		r.HandleFileServer("/", deps.Cfg.HTTP.StaticDir)
	}

	// IM WebSocket 端点
	if deps.Cfg.IM.Enabled && deps.IM != nil {
		r.HandleRaw(http.MethodGet, deps.Cfg.IM.Path, deps.IM.Handler())
	}

	api := r.Group("/api/v1")

	auth := handler.NewAuthHandler(deps.Cfg.JWT)
	auth.RegisterLogin(api) // 登录端点（公开）

	// 受 JWT 保护的路由
	authed := api.Group("", middleware.JWT(deps.Cfg.JWT.Secret))
	auth.RegisterProtected(authed)

	// ---- gen crud registration marker ----
	// order CRUD
	handler.NewOrderHandler(deps.DB).Register(api)

	// 用户 CRUD（示例）
	handler.NewUserHandler(deps.DB).Register(authed)

	// OpenAPI 文档：Swagger UI（/docs）与规范（/openapi.json）。
	// IncludeUndocumented=true 让未显式标注的路由也自动出现在文档中。
	docs := openapi.New(openapi.Config{
		Title:               deps.Cfg.App.Name,
		Version:             "1.0.0",
		IncludeUndocumented: true,
	})
	if err := docs.Mount(r); err != nil {
		deps.Log.Warn("openapi mount failed", "err", err)
	}
}
