package grpcx_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/grpcx"
)

func TestGRPCTLSHealthCheck(t *testing.T) {
	certFile, keyFile, certPool := writeTestCertificate(t)
	s := grpcx.NewServer(config.GRPC{
		Addr: "127.0.0.1:0",
		TLS:  config.GRPCTLS{CertFile: certFile, KeyFile: keyFile},
	}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	conn, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs:    certPool,
		MinVersion: tls.VersionTLS12,
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("TLS health check: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health status = %s", resp.Status)
	}
}

func TestGRPCTLSRejectsInvalidCertificate(t *testing.T) {
	s := grpcx.NewServer(config.GRPC{
		Addr: "127.0.0.1:0",
		TLS: config.GRPCTLS{
			CertFile: filepath.Join(t.TempDir(), "missing-cert.pem"),
			KeyFile:  filepath.Join(t.TempDir(), "missing-key.pem"),
		},
	}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("expected certificate loading error")
	}
	if s.Addr() != "" {
		t.Fatal("listener should not open when certificate loading fails")
	}
}

func writeTestCertificate(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "rapidgo-test"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return certFile, keyFile, pool
}

func TestGRPCMutualTLS(t *testing.T) {
	certFile, keyFile, certPool := writeTestCertificate(t)
	s := grpcx.NewServer(config.GRPC{
		Addr: "127.0.0.1:0",
		TLS: config.GRPCTLS{
			CertFile: certFile, KeyFile: keyFile,
			ClientCAFile: certFile, RequireClientCert: true,
		},
	}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	withoutCertificate, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: certPool, MinVersion: tls.VersionTLS12,
	})))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	_, err = healthpb.NewHealthClient(withoutCertificate).Check(ctx, &healthpb.HealthCheckRequest{})
	cancel()
	_ = withoutCertificate.Close()
	if err == nil {
		t.Fatal("health check without client certificate should fail")
	}

	clientCertificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	withCertificate, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: certPool, Certificates: []tls.Certificate{clientCertificate}, MinVersion: tls.VersionTLS12,
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer withCertificate.Close()
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := healthpb.NewHealthClient(withCertificate).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("mutual TLS health check: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health status = %s", resp.Status)
	}
}

func TestGRPCTLSRejectsInvalidClientCA(t *testing.T) {
	certFile, keyFile, _ := writeTestCertificate(t)
	caFile := filepath.Join(t.TempDir(), "invalid-ca.pem")
	if err := os.WriteFile(caFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := grpcx.NewServer(config.GRPC{
		Addr: "127.0.0.1:0",
		TLS: config.GRPCTLS{
			CertFile: certFile, KeyFile: keyFile, ClientCAFile: caFile,
		},
	}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("expected client CA error")
	}
	if s.Addr() != "" {
		t.Fatal("listener should not open when client CA loading fails")
	}
}

func TestGRPCMutualTLSReloadsClientCA(t *testing.T) {
	oldCert, oldKey, oldPool := writeTestCertificate(t)
	s := grpcx.NewServer(config.GRPC{
		Addr: "127.0.0.1:0",
		TLS: config.GRPCTLS{
			CertFile: oldCert, KeyFile: oldKey,
			ClientCAFile: oldCert, RequireClientCert: true,
		},
	}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())

	dial := func(certFile, keyFile string, roots *x509.CertPool) (*grpc.ClientConn, error) {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, err
		}
		return grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12,
		})))
	}
	oldConn, err := dial(oldCert, oldKey, oldPool)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if _, err := healthpb.NewHealthClient(oldConn).Check(ctx, &healthpb.HealthCheckRequest{}); err != nil {
		cancel()
		t.Fatalf("old client before rotation: %v", err)
	}
	cancel()
	_ = oldConn.Close()

	oldCertPEM, err := os.ReadFile(oldCert)
	if err != nil {
		t.Fatal(err)
	}
	oldKeyPEM, err := os.ReadFile(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	oldClientDir := t.TempDir()
	oldClientCert := filepath.Join(oldClientDir, "client.pem")
	oldClientKey := filepath.Join(oldClientDir, "client-key.pem")
	if err := os.WriteFile(oldClientCert, oldCertPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldClientKey, oldKeyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	newCert, newKey, _ := writeTestCertificate(t)
	newCA, err := os.ReadFile(newCert)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(oldCert, newCA, 0o600); err != nil {
		t.Fatal(err)
	}
	newConn, err := dial(newCert, newKey, oldPool)
	if err != nil {
		t.Fatal(err)
	}
	defer newConn.Close()
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := healthpb.NewHealthClient(newConn).Check(ctx, &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("new CA client rejected: %v", err)
	}

	oldClientConn, err := dial(oldClientCert, oldClientKey, oldPool)
	if err == nil {
		defer oldClientConn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := healthpb.NewHealthClient(oldClientConn).Check(ctx, &healthpb.HealthCheckRequest{}); err == nil {
			t.Fatal("old CA client should be rejected after CA rotation")
		}
	}
}
