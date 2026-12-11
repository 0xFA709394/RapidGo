package cli

import (
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/config"
)

func TestDoctorFindsProductionRisks(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.App.Name = "app"
	findings := Doctor(cfg)
	var text strings.Builder
	for _, finding := range findings {
		text.WriteString(finding.Level + ": " + finding.Message + "\n")
	}
	for _, want := range []string{"jwt.secret 为空", "生产 CORS 为空", "未启用 TLS", "max_body_bytes"} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, text.String())
		}
	}
}

func TestDoctorTLSMismatch(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = "cert.pem"
	cfg.GRPC.Enabled = true
	cfg.GRPC.TLS.CertFile = "cert.pem"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "key_file") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected key_file error: %+v", findings)
	}
	grpcFound := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "grpc.tls") {
			grpcFound = true
		}
	}
	if !grpcFound {
		t.Fatalf("expected grpc tls error: %+v", findings)
	}
}

func TestDoctorJSON(t *testing.T) {
	data, err := DoctorJSON(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "[") || !strings.Contains(string(data), `"Level"`) {
		t.Fatalf("unexpected JSON: %s", data)
	}
}

func TestDoctorChecksFiles(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = "/definitely/missing/cert.pem"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "http.tls.cert_file 不存在") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing cert error: %+v", findings)
	}
}
