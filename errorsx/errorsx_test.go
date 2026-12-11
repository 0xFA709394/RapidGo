package errorsx

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
)

func TestNewAndFrom(t *testing.T) {
	e := New(CodeNotFound, "user not found")
	if e.HTTPStatus() != 404 || e.GRPCCode() != codes.NotFound {
		t.Fatalf("unexpected mapping: http=%d grpc=%s", e.HTTPStatus(), e.GRPCCode())
	}

	if got := From(nil); got != nil {
		t.Fatal("From(nil) should be nil")
	}
	if got := From(e); got != e {
		t.Fatal("From should pass through *Error")
	}
	wrapped := fmt.Errorf("db fail: %w", errors.New("timeout"))
	got := From(wrapped)
	if got.Code != CodeInternal || got.cause == nil {
		t.Fatalf("From should wrap as internal: %+v", got)
	}
}

func TestUnwrapChain(t *testing.T) {
	inner := errors.New("io timeout")
	e := Wrap(inner, CodeDB, "query failed")
	if !errors.Is(e, inner) {
		t.Fatal("errors.Is should find cause")
	}
	if e.Error() != "query failed: io timeout" {
		t.Fatalf("unexpected message: %s", e.Error())
	}
}

func TestHTTPStatusMapping(t *testing.T) {
	cases := []struct {
		code int
		want int
	}{
		{CodeOK, 200},
		{CodeValidation, 400},
		{CodeUnauthorized, 401},
		{CodeForbidden, 403},
		{CodeNotFound, 404},
		{CodeConflict, 409},
		{CodeGone, 410},
		{CodeTooManyRequests, 429},
		{CodeUnavailable, 503},
		{CodeTimeout, 504},
		{CodeInternal, 500},
		{CodeDB, 500},
		{42345, 400}, // 客户端段内的自定义码
		{52345, 500}, // 服务端段内的自定义码
	}
	for _, c := range cases {
		got := New(c.code, "x").HTTPStatus()
		if got != c.want {
			t.Fatalf("code %d -> http %d, want %d", c.code, got, c.want)
		}
	}
}

func TestGRPCCodeMapping(t *testing.T) {
	cases := []struct {
		code int
		want codes.Code
	}{
		{CodeBadRequest, codes.InvalidArgument},
		{CodeUnauthorized, codes.Unauthenticated},
		{CodeForbidden, codes.PermissionDenied},
		{CodeNotFound, codes.NotFound},
		{CodeConflict, codes.AlreadyExists},
		{CodeGone, codes.NotFound},
		{CodeTooManyRequests, codes.ResourceExhausted},
		{CodeUnavailable, codes.Unavailable},
		{CodeTimeout, codes.DeadlineExceeded},
		{CodeInternal, codes.Internal},
	}
	for _, c := range cases {
		got := New(c.code, "x").GRPCCode()
		if got != c.want {
			t.Fatalf("code %d -> grpc %s, want %s", c.code, got, c.want)
		}
	}
}

func TestFromContextDeadlineExceeded(t *testing.T) {
	cause := fmt.Errorf("downstream call: %w", context.DeadlineExceeded)
	got := From(cause)
	if got.Code != CodeTimeout || got.HTTPStatus() != 504 || got.GRPCCode() != codes.DeadlineExceeded {
		t.Fatalf("deadline mapping = code %d, HTTP %d, gRPC %s", got.Code, got.HTTPStatus(), got.GRPCCode())
	}
	if !errors.Is(got, context.DeadlineExceeded) {
		t.Fatal("deadline cause should remain in error chain")
	}
}

func TestFromJoinedErrorFindsBusinessError(t *testing.T) {
	notFound := New(CodeNotFound, "record missing")
	joined := errors.Join(errors.New("other component"), fmt.Errorf("query: %w", notFound))
	if got := From(joined); got != notFound {
		t.Fatalf("From(joined) = %#v, want original business error", got)
	}
}
