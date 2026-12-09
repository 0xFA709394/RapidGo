package config

import (
	"strings"
	"testing"
	"time"
)

func TestGRPCUnaryTimeoutValidation(t *testing.T) {
	cfg := Default()
	cfg.GRPC.Enabled = true
	cfg.GRPC.UnaryTimeout = -time.Second
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "grpc.unary_timeout") {
		t.Fatalf("Validate() error = %v", err)
	}
}
