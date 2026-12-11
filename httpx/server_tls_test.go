package httpx_test

import (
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
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
)

func writeTestCertificate(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	certFile, keyFile, _ = writeTestCertificateSerial(t, t.TempDir(), 1)
	return certFile, keyFile
}

func writeTestCertificateSerial(t *testing.T, dir string, serial int64) (certFile, keyFile string, serialNumber *big.Int) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, big.NewInt(serial)
}

func TestServerTLSAndTLS13Minimum(t *testing.T) {
	certFile, keyFile := writeTestCertificate(t)
	newServer := func(minVersion string) *httpx.Server {
		s := httpx.NewServer(config.HTTP{
			Addr:              "127.0.0.1:0",
			ReadHeaderTimeout: time.Second,
			MaxHeaderBytes:    1024,
			TLS:               config.TLS{CertFile: certFile, KeyFile: keyFile, MinVersion: minVersion},
		}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.Router().GET("/hello", func(c *httpx.Ctx) error { return c.OK("hello") })
		return s
	}
	client := func(maxVersion uint16) *http.Client {
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, MaxVersion: maxVersion,
		}}}
	}

	s := newServer("1.3")
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(t.Context()) })
	if resp, err := client(tls.VersionTLS12).Get("https://" + s.Addr() + "/hello"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("TLS 1.2 client should be rejected by min_version=1.3")
	}
	resp, err := client(tls.VersionTLS13).Get("https://" + s.Addr() + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = s.Stop(t.Context())
}

func TestServerStartRejectsInvalidTLS(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certFile, []byte("not a cert"), 0o600)
	_ = os.WriteFile(keyFile, []byte("not a key"), 0o600)
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0",
		TLS:  config.TLS{CertFile: certFile, KeyFile: keyFile},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Start(t.Context()); err == nil {
		_ = s.Stop(t.Context())
		t.Fatal("invalid TLS files should fail Start")
	}
}

func TestServerMaxHeaderBytes(t *testing.T) {
	s := httpx.NewServer(config.HTTP{
		Addr:              "127.0.0.1:0",
		ReadHeaderTimeout: time.Second,
		MaxHeaderBytes:    512,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().GET("/hello", func(c *httpx.Ctx) error { return c.OK("hello") })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(t.Context()) })
	req, err := http.NewRequest(http.MethodGet, "http://"+s.Addr()+"/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Large", strings.Repeat("a", 8192))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// 某些 transport 会在服务端拒绝后直接返回连接错误，也视为防护生效。
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status = %d, want 431", resp.StatusCode)
	}
}

func TestServerTLSReloadsCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, firstSerial := writeTestCertificateSerial(t, dir, 1)
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0",
		TLS:  config.TLS{CertFile: certFile, KeyFile: keyFile},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().GET("/", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(t.Context())
	client := func() *http.Client {
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	}
	getSerial := func() *big.Int {
		resp, err := client().Get("https://" + s.Addr() + "/")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.TLS.PeerCertificates[0].SerialNumber
	}
	if got := getSerial(); got.Cmp(firstSerial) != 0 {
		t.Fatalf("first serial = %s, want %s", got, firstSerial)
	}
	time.Sleep(20 * time.Millisecond)
	_, _, secondSerial := writeTestCertificateSerial(t, dir, 2)
	if got := getSerial(); got.Cmp(secondSerial) != 0 {
		t.Fatalf("reloaded serial = %s, want %s", got, secondSerial)
	}
}

func writeMTLSCertificates(t *testing.T, dir string) (caFile, serverCert, serverKey, clientCert, clientKey string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, der []byte, key *ecdsa.PrivateKey, typ string) (certPath, keyPath string) {
		certPath = filepath.Join(dir, name+".pem")
		keyPath = filepath.Join(dir, name+"-key.pem")
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: keyDER}), 0o600); err != nil {
			t.Fatal(err)
		}
		return certPath, keyPath
	}
	caFile, _ = write("ca", caDER, caKey, "EC PRIVATE KEY")
	makeLeaf := func(serial int64, usage x509.ExtKeyUsage, ip net.IP) ([]byte, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "127.0.0.1"},
			NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
			KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage: []x509.ExtKeyUsage{usage},
		}
		if ip != nil {
			template.IPAddresses = []net.IP{ip}
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return der, key
	}
	serverDER, serverKeyPair := makeLeaf(2, x509.ExtKeyUsageServerAuth, net.ParseIP("127.0.0.1"))
	serverCert, serverKey = write("server", serverDER, serverKeyPair, "EC PRIVATE KEY")
	clientDER, clientKeyPair := makeLeaf(3, x509.ExtKeyUsageClientAuth, nil)
	clientCert, clientKey = write("client", clientDER, clientKeyPair, "EC PRIVATE KEY")
	return caFile, serverCert, serverKey, clientCert, clientKey
}

func TestServerMTLS(t *testing.T) {
	caFile, serverCert, serverKey, clientCert, clientKey := writeMTLSCertificates(t, t.TempDir())
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0",
		TLS: config.TLS{
			CertFile: serverCert, KeyFile: serverKey,
			ClientCAFile: caFile, RequireClientCert: true,
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().GET("/", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(t.Context())
	without := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if resp, err := without.Get("https://" + s.Addr() + "/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("client without certificate should be rejected")
	}
	pair, err := tls.LoadX509KeyPair(clientCert, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	with := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, Certificates: []tls.Certificate{pair},
	}}}
	resp, err := with.Get("https://" + s.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func writeClientCA(t *testing.T, dir string) (caFile, clientCert, clientKey string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(10), Subject: pkix.Name{CommonName: "rotated-ca"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	clientKeyPair, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(11), Subject: pkix.Name{CommonName: "rotated-client"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caCert, &clientKeyPair.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	clientKeyDER, err := x509.MarshalECPrivateKey(clientKeyPair)
	if err != nil {
		t.Fatal(err)
	}
	caFile = filepath.Join(dir, "rotated-ca.pem")
	clientCert = filepath.Join(dir, "rotated-client.pem")
	clientKey = filepath.Join(dir, "rotated-client-key.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clientCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clientKey, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: clientKeyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return caFile, clientCert, clientKey
}

func TestServerMTLSReloadsClientCA(t *testing.T) {
	caFile, serverCert, serverKey, clientCert, clientKey := writeMTLSCertificates(t, t.TempDir())
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0",
		TLS: config.TLS{
			CertFile: serverCert, KeyFile: serverKey,
			ClientCAFile: caFile, RequireClientCert: true,
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().GET("/", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(t.Context())

	client := func(certFile, keyFile string) *http.Client {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, Certificates: []tls.Certificate{pair},
		}}}
	}
	oldClient := client(clientCert, clientKey)
	if resp, err := oldClient.Get("https://" + s.Addr() + "/"); err != nil {
		t.Fatal(err)
	} else {
		_ = resp.Body.Close()
	}

	rotatedCA, rotatedCert, rotatedKey := writeClientCA(t, t.TempDir())
	newCA, err := os.ReadFile(rotatedCA)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(caFile, newCA, 0o600); err != nil {
		t.Fatal(err)
	}
	newClient := client(rotatedCert, rotatedKey)
	if resp, err := newClient.Get("https://" + s.Addr() + "/"); err != nil {
		t.Fatalf("new CA client rejected: %v", err)
	} else {
		_ = resp.Body.Close()
	}
	rejected := client(clientCert, clientKey)
	if resp, err := rejected.Get("https://" + s.Addr() + "/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("old CA client should be rejected after CA rotation")
	}
}
