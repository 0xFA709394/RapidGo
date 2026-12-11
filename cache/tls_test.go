package cache

import (
	"testing"

	"github.com/rapidgo/rapidgo/config"
)

func TestRedisTLSConfigValidation(t *testing.T) {
	if _, err := redisTLSConfig(config.RedisTLS{Enabled: true, CAFile: "/missing/ca.pem"}); err == nil {
		t.Fatal("missing CA should fail")
	}
	if _, err := redisTLSConfig(config.RedisTLS{Enabled: true, CertFile: "/missing/cert.pem", KeyFile: "/missing/key.pem"}); err == nil {
		t.Fatal("missing client certificate should fail")
	}
	cfg, err := redisTLSConfig(config.RedisTLS{Enabled: true, MinVersion: "1.3", InsecureSkipVerify: true})
	if err != nil || cfg.MinVersion == 0 {
		t.Fatalf("tls config = %+v %v", cfg, err)
	}
	if cfg, err := redisTLSConfig(config.RedisTLS{}); err != nil || cfg != nil {
		t.Fatalf("disabled tls = %+v %v", cfg, err)
	}
}
