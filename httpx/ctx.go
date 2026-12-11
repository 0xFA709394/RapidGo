// Package httpx 基于标准库 net/http（Go 1.22+ 增强路由）的 HTTP 服务组件：
// 路由分组、中间件链、统一响应格式 {"code","msg","data"}、请求绑定与校验。
package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/logx"

	"github.com/rapidgo/rapidgo/validator"
)

// HandlerFunc 框架统一处理函数签名：返回 error 即按统一错误格式响应。
type HandlerFunc func(c *Ctx) error

// Middleware 标准 HTTP 中间件类型。
type Middleware func(http.Handler) http.Handler

// Ctx 单次请求上下文：包装 http.ResponseWriter / *http.Request。
type Ctx struct {
	W         http.ResponseWriter
	R         *http.Request
	wrote     bool
	reqLogger *slog.Logger
}

// ---- 请求上下文键 ----

type ctxKeyReqID struct{}

// WithRequestID 将请求 ID 存入 context（middleware 包调用）。
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyReqID{}, id)
}

// RequestIDFrom 从 context 取请求 ID；不存在返回空串。
func RequestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyReqID{}).(string); ok {
		return v
	}
	return ""
}

func newCtx(w http.ResponseWriter, r *http.Request) *Ctx {
	return &Ctx{W: w, R: r}
}

// Param 返回路由路径参数（Go 1.22 通配符，如 {id}）。
func (c *Ctx) Param(name string) string { return c.R.PathValue(name) }

// Query 返回 URL 查询参数。
func (c *Ctx) Query(name string) string { return c.R.URL.Query().Get(name) }

// QueryInt 返回整型查询参数，缺失或非法时返回 fallback。
func (c *Ctx) QueryInt(name string, fallback int) int {
	s := c.Query(name)
	if s == "" {
		return fallback
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}

// BindOptions 配置请求绑定。MaxBodyBytes<=0 使用默认 8 MiB；
// DisallowUnknownFields 仅影响 JSON，未知字段返回 CodeBadRequest。
type BindOptions struct {
	DisallowUnknownFields bool
	MaxBodyBytes          int64
}

// Bind 解析 JSON、URL-encoded 或 multipart 表单并执行 validate 校验。
// JSON 为空 body 时仅校验；表单使用 form 标签，支持重复值和逗号分隔字符串切片。
func isPayloadTooLarge(err error) bool {
	var maxBytesErr *http.MaxBytesError
	return errors.As(err, &maxBytesErr)
}

func (c *Ctx) Bind(v any) error {
	return c.BindWithOptions(v, BindOptions{})
}

// BindWithOptions 按选项绑定请求，支持严格 JSON 字段和路由级 Body 上限。
func (c *Ctx) BindWithOptions(v any, opts BindOptions) error {
	limit := opts.MaxBodyBytes
	if limit <= 0 {
		limit = maxBodyBytes
	}
	if c.R.Body == nil {
		c.R.Body = http.NoBody
	}
	contentType := c.R.Header.Get("Content-Type")
	mediaType := ""
	if contentType != "" {
		parsed, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid Content-Type")
		}
		mediaType = parsed
	}
	switch mediaType {
	case "application/x-www-form-urlencoded":
		c.R.Body = http.MaxBytesReader(c.W, c.R.Body, limit)
		if err := c.R.ParseForm(); err != nil {
			if isPayloadTooLarge(err) {
				return errorsx.Wrap(err, errorsx.CodePayloadTooLarge, "request body too large")
			}
			return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid form body")
		}
		return bindValues(v, c.R.PostForm, "form")
	case "multipart/form-data":
		c.R.Body = http.MaxBytesReader(c.W, c.R.Body, limit)
		if err := c.R.ParseMultipartForm(limit); err != nil {
			if isPayloadTooLarge(err) {
				return errorsx.Wrap(err, errorsx.CodePayloadTooLarge, "request body too large")
			}
			return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid multipart form")
		}
		return bindValues(v, url.Values(c.R.MultipartForm.Value), "form")
	default:
		if c.R.Body != nil {
			readLimit := limit
			if limit < int64(^uint64(0)>>1) {
				readLimit++
			}
			data, err := io.ReadAll(io.LimitReader(c.R.Body, readLimit))
			if err != nil {
				if isPayloadTooLarge(err) {
					return errorsx.Wrap(err, errorsx.CodePayloadTooLarge, "request body too large")
				}
				return errorsx.Wrap(err, errorsx.CodeBadRequest, "read body failed")
			}
			if int64(len(data)) > limit {
				return errorsx.New(errorsx.CodePayloadTooLarge, "request body too large")
			}
			if len(data) > 0 {
				decoder := json.NewDecoder(bytes.NewReader(data))
				if opts.DisallowUnknownFields {
					decoder.DisallowUnknownFields()
				}
				if err := decoder.Decode(v); err != nil {
					return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid json body")
				}
				var extra any
				if err := decoder.Decode(&extra); err != io.EOF {
					return errorsx.New(errorsx.CodeBadRequest, "invalid json body")
				}
			}
		}
		if err := getValidator().Struct(v); err != nil {
			return validationError(err)
		}
		return nil
	}
}

const maxBodyBytes = 8 << 20 // 8MB

var (
	validateOnce   sync.Once
	validate       *validator.Validate
	validationTags sync.Map
)

func getValidator() *validator.Validate {
	validateOnce.Do(func() {
		validate = validator.New(validator.WithRequiredStructEnabled())
	})
	return validate
}

// RegisterValidation 注册自定义校验标签，供 Bind/BindQuery 的 validate 标签使用。
// 应在应用启动、接收请求前完成注册；tag 或 fn 为空时返回错误。
func RegisterValidation(tag string, fn validator.Func) error {
	if tag == "" || fn == nil {
		return errors.New("httpx: validation tag and function required")
	}
	if _, loaded := validationTags.LoadOrStore(tag, struct{}{}); loaded {
		return fmt.Errorf("httpx: validation tag %s already registered", tag)
	}
	if err := getValidator().RegisterValidation(tag, fn); err != nil {
		validationTags.Delete(tag)
		return fmt.Errorf("httpx: register validation %s: %w", tag, err)
	}
	return nil
}

func validationError(err error) error {
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		msg := ""
		for i, fe := range ve {
			if i > 0 {
				msg += "; "
			}
			msg += fmt.Sprintf("%s %s", fe.Field(), fe.Tag())
		}
		return errorsx.New(errorsx.CodeValidation, msg)
	}
	return errorsx.Wrap(err, errorsx.CodeValidation, "validation failed")
}

// Wrote 报告响应是否已写出。
func (c *Ctx) Wrote() bool { return c.wrote }

// Log 返回带请求上下文的 logger（由中间件注入，含 request id）。
func (c *Ctx) Log() *slog.Logger {
	if c.reqLogger != nil {
		return c.reqLogger
	}
	return logx.FromContext(c.R.Context())
}

// ---- 响应 ----

// envelope 统一响应结构。
type envelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

// JSON 以指定状态码写出 JSON。
func (c *Ctx) JSON(status int, v any) error {
	return writeJSON(c.W, status, v, &c.wrote)
}

// OK 写出成功响应：{"code":0,"msg":"ok","data":data}。
func (c *Ctx) OK(data any) error {
	return WriteEnvelope(c.W, http.StatusOK, errorsx.CodeOK, "ok", data, &c.wrote)
}

// PageOK 写出分页成功响应：data 为 {"list":..., "total":...}。
func (c *Ctx) PageOK(list any, total int64) error {
	return c.OK(map[string]any{"list": list, "total": total})
}

// writeJSON 编码并写出 JSON。
func writeJSON(w http.ResponseWriter, status int, v any, wrote *bool) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if wrote != nil {
		*wrote = true
	}
	return json.NewEncoder(w).Encode(v)
}

// WriteEnvelope 写出统一格式响应；供本包与 middleware 复用。
func WriteEnvelope(w http.ResponseWriter, status, code int, msg string, data any, wrote *bool) error {
	return writeJSON(w, status, envelope{Code: code, Msg: msg, Data: data}, wrote)
}

// WriteError 按业务错误写出响应。
func WriteError(w http.ResponseWriter, err error, wrote *bool) {
	e := errorsx.From(err)
	_ = WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, wrote)
}
