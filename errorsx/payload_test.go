package errorsx

import (
	"testing"

	"google.golang.org/grpc/codes"
)

func TestPayloadTooLargeMapping(t *testing.T) {
	err := New(CodePayloadTooLarge, "too large")
	if err.HTTPStatus() != 413 {
		t.Fatalf("http status = %d", err.HTTPStatus())
	}
	if err.GRPCCode() != codes.ResourceExhausted {
		t.Fatalf("grpc code = %v", err.GRPCCode())
	}
}
