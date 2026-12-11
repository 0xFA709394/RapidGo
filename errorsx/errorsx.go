// Package errorsx 提供统一业务错误码与错误类型。
//
// 错误码规范：
//
//	0            成功
//	40000-49999  客户端错误（参数、鉴权、限流等）
//	50000-59999  服务端错误（内部异常、依赖故障等）
//
// 统一响应格式为 {"code":0,"msg":"ok","data":...}，HTTP 状态码与 gRPC status
// 均可从错误码自动推导。
package errorsx

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
)

// 预置错误码。
const (
	CodeOK              = 0
	CodeBadRequest      = 40000 // 通用参数错误
	CodeValidation      = 40001 // 参数校验失败
	CodeUnauthorized    = 40100 // 未登录 / token 无效
	CodeForbidden       = 40300 // 无权限
	CodeNotFound        = 40400 // 资源不存在
	CodeConflict        = 40900 // 资源冲突
	CodeGone            = 41000 // 资源已下线（如 API 版本 sunset）
	CodePayloadTooLarge = 41300 // 请求体/上传超过上限
	CodeTooManyRequests = 42900 // 限流
	CodeInternal        = 50000 // 内部错误
	CodeDB              = 50100 // 数据库错误
	CodeCache           = 50200 // 缓存错误
	CodeMQ              = 50300 // 消息队列错误
	CodeUnavailable     = 50400 // 依赖服务不可用
	CodeTimeout         = 50500 // 请求处理超时
)

// Error 统一业务错误类型，实现 error 接口。
type Error struct {
	Code  int    `json:"code"`
	Msg   string `json:"msg"`
	cause error  `json:"-"`
}

// New 创建业务错误。
func New(code int, msg string) *Error {
	return &Error{Code: code, Msg: msg}
}

// Wrap 包装底层错误，保留 cause 用于日志与 Unwrap 链。
func Wrap(cause error, code int, msg string) *Error {
	if cause == nil {
		return &Error{Code: code, Msg: msg}
	}
	return &Error{Code: code, Msg: msg, cause: cause}
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %v", e.Msg, e.cause)
	}
	return e.Msg
}

func (e *Error) Unwrap() error { return e.cause }

// From 将任意 error 规整为 *Error：nil 返回 nil；已是 *Error 原样返回；
// context.DeadlineExceeded 映射 CodeTimeout，其他错误包装为 CodeInternal。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if ok := errors.As(err, &e); ok && e != nil {
		return e
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Wrap(err, CodeTimeout, "request timeout")
	}
	return Wrap(err, CodeInternal, "internal error")
}

// HTTPStatus 由业务错误码推导 HTTP 状态码。
func (e *Error) HTTPStatus() int {
	switch {
	case e.Code == CodeOK:
		return 200
	case e.Code >= 40000 && e.Code < 50000:
		switch e.Code {
		case CodeUnauthorized:
			return 401
		case CodeForbidden:
			return 403
		case CodeNotFound:
			return 404
		case CodeConflict:
			return 409
		case CodeGone:
			return 410
		case CodePayloadTooLarge:
			return 413
		case CodeTooManyRequests:
			return 429
		default:
			return 400
		}
	case e.Code == CodeUnavailable:
		return 503
	case e.Code == CodeTimeout:
		return 504
	default:
		return 500
	}
}

// GRPCCode 由业务错误码推导 gRPC status code。
func (e *Error) GRPCCode() codes.Code {
	switch e.Code {
	case CodeOK:
		return codes.OK
	case CodeValidation, CodeBadRequest:
		return codes.InvalidArgument
	case CodeUnauthorized:
		return codes.Unauthenticated
	case CodeForbidden:
		return codes.PermissionDenied
	case CodeNotFound:
		return codes.NotFound
	case CodeConflict:
		return codes.AlreadyExists
	case CodeGone:
		return codes.NotFound
	case CodePayloadTooLarge:
		return codes.ResourceExhausted
	case CodeTooManyRequests:
		return codes.ResourceExhausted
	case CodeUnavailable:
		return codes.Unavailable
	case CodeTimeout:
		return codes.DeadlineExceeded
	default:
		return codes.Internal
	}
}
