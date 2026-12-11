package cache

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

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

func TestRedisTLSConfigReloadableClientCert(t *testing.T) {
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "redis-client"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile := filepath.Join(dir, "client.pem")
	keyFile := filepath.Join(dir, "client-key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := redisTLSConfig(config.RedisTLS{Enabled: true, CertFile: certFile, KeyFile: keyFile, MinVersion: "1.2"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GetCertificate == nil || cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("tls config = %+v", cfg)
	}
}

func TestOpenRejectsInvalidTLS(t *testing.T) {
	_, err := Open(config.Redis{
		Enabled: true, Addr: "127.0.0.1:1",
		TLS: config.RedisTLS{Enabled: true, CAFile: "/missing/ca.pem"},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil {
		t.Fatal("invalid TLS config should fail Open")
	}
}

func TestOpenWiresSlowLog(t *testing.T) {
	mr := miniredis.RunT(t)
	var buf bytes.Buffer
	client, err := Open(config.Redis{
		Enabled: true, Driver: "redisx", Addr: mr.Addr(),
		SlowQueryThreshold: time.Nanosecond,
	}, slog.New(slog.NewTextHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Stop(context.Background())
	if err := client.Set(context.Background(), "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "slow redis command") {
		t.Fatalf("slow log missing:\n%s", buf.String())
	}
}
