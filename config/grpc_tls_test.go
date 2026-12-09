package config

import (
	"strings"
	"testing"
)

func TestGRPCTLSRequiresCertificatePair(t *testing.T) {
	cfg := Default()
	cfg.GRPC.Enabled = true
	cfg.GRPC.TLS.CertFile = "server-cert.pem"
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "grpc.tls") {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestGRPCTLSClientAuthValidation(t *testing.T) {
	t.Run("require client CA", func(t *testing.T) {
		cfg := Default()
		cfg.GRPC.Enabled = true
		cfg.GRPC.TLS.RequireClientCert = true
		if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "client_ca_file") {
			t.Fatalf("Validate() error = %v", err)
		}
	})
	t.Run("client CA requires server certificate", func(t *testing.T) {
		cfg := Default()
		cfg.GRPC.Enabled = true
		cfg.GRPC.TLS.ClientCAFile = "client-ca.pem"
		if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "服务端证书") {
			t.Fatalf("Validate() error = %v", err)
		}
	})
}
