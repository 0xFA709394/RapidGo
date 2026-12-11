package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCertKey(t *testing.T, certPath, keyPath string, serial int64, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReloadObserver(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	first := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	writeCertKey(t, certPath, keyPath, 1, first)
	reloader, err := New(certPath, keyPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	var observed time.Time
	reloader.SetReloadObserver(func(at time.Time) { observed = at })
	if !observed.Equal(first) {
		t.Fatalf("initial observer = %v, want %v", observed, first)
	}
	time.Sleep(20 * time.Millisecond)
	second := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	writeCertKey(t, certPath, keyPath, 2, second)
	if _, err := reloader.GetCertificate(nil); err != nil {
		t.Fatal(err)
	}
	if !observed.Equal(second) {
		t.Fatalf("reload observer = %v, want %v", observed, second)
	}
}
