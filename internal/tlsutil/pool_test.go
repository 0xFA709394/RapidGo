package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCA(t *testing.T, path string, serial int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: fmt.Sprintf("test-ca-%d", serial)},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPoolReloader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.pem")
	writeCA(t, path, 1)
	reloader, err := NewPool(path)
	if err != nil {
		t.Fatal(err)
	}
	first := append([][]byte(nil), reloader.current().Subjects()...)
	if len(first) != 1 {
		t.Fatalf("subjects = %d", len(first))
	}
	time.Sleep(10 * time.Millisecond)
	writeCA(t, path, 2)
	second, err := reloader.Pool()
	if err != nil {
		t.Fatal(err)
	}
	subjects := second.Subjects()
	if len(subjects) != 1 || string(subjects[0]) == string(first[0]) {
		t.Fatal("CA pool did not reload")
	}
	if err := os.WriteFile(path, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reloader.Pool(); err == nil {
		t.Fatal("invalid CA should fail")
	}
	if reloader.current() == nil {
		t.Fatal("old CA pool should be kept")
	}
	if _, err := NewPool(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if reloader.NotAfter().IsZero() {
		t.Fatal("client CA expiry should be set")
	}
}
