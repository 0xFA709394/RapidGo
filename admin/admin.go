// Package admin 提供受保护的管理端点：cron 任务查看/手动执行、
// worker 运行统计与聚合健康检查。必须显式提供 Authorizer。
package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/cronx"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/worker"
)

// Authorizer 校验管理请求；返回非 nil 时按 errorsx 语义写响应。
// 典型实现：要求 JWT 已认证且角色包含 admin。
type Authorizer func(*http.Request) error

// Options 配置管理端点。
type Options struct {
	Prefix     string        // 默认 /admin
	Authorize  Authorizer    // 必填，禁止裸奔
	RunTimeout time.Duration // 手动执行任务超时，默认 30s

	Jobs   *cronx.Server
	Worker *worker.Pool
	Health *health.Registry
}

// Handler 管理端点集合。
type Handler struct {
	prefix     string
	authorize  Authorizer
	runTimeout time.Duration
	jobs       *cronx.Server
	worker     *worker.Pool
	health     *health.Registry
	registered bool
}

// New 创建管理端点；Authorizer 与至少一个依赖必填。
func New(opts Options) (*Handler, error) {
	if opts.Authorize == nil {
		return nil, errors.New("admin: authorizer required")
	}
	if opts.Jobs == nil && opts.Worker == nil && opts.Health == nil {
		return nil, errors.New("admin: at least one of jobs, worker or health required")
	}
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix == "" {
		prefix = "/admin"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return nil, errors.New("admin: invalid prefix")
	}
	if opts.RunTimeout <= 0 {
		opts.RunTimeout = 30 * time.Second
	}
	return &Handler{
		prefix:     prefix,
		authorize:  opts.Authorize,
		runTimeout: opts.RunTimeout,
		jobs:       opts.Jobs,
		worker:     opts.Worker,
		health:     opts.Health,
	}, nil
}

// Prefix 返回挂载前缀。
func (h *Handler) Prefix() string { return h.prefix }

// Register 注册管理路由。同一 Handler 只能注册一次。
func (h *Handler) Register(r *httpx.Router) error {
	if r == nil {
		return errors.New("admin: router required")
	}
	if h.registered {
		return errors.New("admin: already registered")
	}
	group := r.Group(h.prefix, h.authMiddleware)
	if h.jobs != nil {
		group.GET("/cron", h.listJobs)
		group.POST("/cron/{name}/run", h.runJob)
	}
	if h.worker != nil {
		group.GET("/worker", h.workerStats)
	}
	if h.health != nil {
		group.GET("/health", h.healthCheck)
	}
	h.registered = true
	return nil
}

func (h *Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h.authorize(r); err != nil {
			e := errorsx.From(err)
			_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) listJobs(c *httpx.Ctx) error {
	return c.OK(h.jobs.Jobs())
}

func (h *Handler) runJob(c *httpx.Ctx) error {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" {
		return errorsx.New(errorsx.CodeBadRequest, "job name required")
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), h.runTimeout)
	defer cancel()
	if err := h.jobs.Run(ctx, name); err != nil {
		switch {
		case errors.Is(err, cronx.ErrJobNotFound):
			return errorsx.New(errorsx.CodeNotFound, "job not found")
		case errors.Is(err, cronx.ErrJobLocked):
			return errorsx.New(errorsx.CodeConflict, "job is running")
		case errors.Is(err, context.DeadlineExceeded):
			return errorsx.New(errorsx.CodeTimeout, "job timed out")
		default:
			return errorsx.Wrap(err, errorsx.CodeInternal, "job failed")
		}
	}
	return c.OK(map[string]any{"name": name, "status": "completed"})
}

func (h *Handler) workerStats(c *httpx.Ctx) error {
	return c.OK(h.worker.Stats())
}

func (h *Handler) healthCheck(c *httpx.Ctx) error {
	results := h.health.Check(c.R.Context())
	failed := map[string]string{}
	checks := make(map[string]string, len(results))
	for name, err := range results {
		if err != nil {
			failed[name] = err.Error()
			checks[name] = err.Error()
		} else {
			checks[name] = "ok"
		}
	}
	status := http.StatusOK
	state := "ok"
	code := errorsx.CodeOK
	if len(failed) > 0 {
		status = http.StatusServiceUnavailable
		state = "unavailable"
		code = errorsx.CodeUnavailable
	}
	return c.JSON(status, map[string]any{
		"code": code,
		"msg":  state,
		"data": map[string]any{"status": state, "checks": checks, "failed": failed},
	})
}
