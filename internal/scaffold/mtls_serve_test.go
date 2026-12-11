package scaffold

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGeneratedProjectRequiresClientCert(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated mTLS runtime test in short mode")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not available")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "myapp")
	if err := CreateProject(dir, ProjectData{
		Name:         "myapp",
		Module:       "example.com/myapp",
		Framework:    "github.com/rapidgo/rapidgo",
		FrameworkRel: root,
		GoVersion:    "1.27",
	}); err != nil {
		t.Fatal(err)
	}
	runOpenSSL := func(args ...string) {
		t.Helper()
		cmd := exec.Command("openssl", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("openssl %v: %v\n%s", args, err, out)
		}
	}
	runOpenSSL("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", "ca.key", "-out", "ca.crt", "-days", "1", "-subj", "/CN=TestCA")
	runOpenSSL("req", "-newkey", "rsa:2048", "-nodes", "-keyout", "server.key", "-out", "server.csr", "-subj", "/CN=localhost")
	runOpenSSL("x509", "-req", "-in", "server.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-out", "server.crt", "-days", "1")
	runOpenSSL("req", "-newkey", "rsa:2048", "-nodes", "-keyout", "client.key", "-out", "client.csr", "-subj", "/CN=client")
	runOpenSSL("x509", "-req", "-in", "client.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-out", "client.crt", "-days", "1")

	configPath := filepath.Join(dir, "configs/config.yaml")
	configBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	oldTLS := `  # tls:
  #   cert_file: "cert.pem"
  #   key_file: "key.pem"
  #   client_ca_file: ""    # 可选：mTLS 客户端 CA
  #   require_client_cert: false
  #   min_version: "1.2"    # 1.2（默认）|1.3`
	newTLS := "  tls:\n    cert_file: \"" + filepath.Join(dir, "server.crt") + "\"\n    key_file: \"" + filepath.Join(dir, "server.key") +
		"\"\n    client_ca_file: \"" + filepath.Join(dir, "ca.crt") + "\"\n    require_client_cert: true\n    min_version: \"1.2\""
	configText := strings.Replace(string(configBytes), oldTLS, newTLS, 1)
	if configText == string(configBytes) {
		t.Fatal("TLS config block not found")
	}
	if err := os.WriteFile(configPath, []byte(configText), 0o644); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(), "GOCACHE=/tmp/rapidgo-gocache", "GOPROXY=off", "GOTOOLCHAIN=local")
	for _, step := range [][]string{{"mod", "tidy"}, {"build", "-o", "server", "./cmd/server"}} {
		cmd := exec.Command("go", step...)
		cmd.Dir = dir
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", step, err, out)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	run := exec.Command(filepath.Join(dir, "server"))
	run.Dir = dir
	run.Env = append(env, "RAPIDGO_HTTP_ADDR="+addr, "RAPIDGO_APP_ENV=test")
	output := &writer{}
	run.Stdout = output
	run.Stderr = output
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if run.Process != nil {
			_ = run.Process.Kill()
			_, _ = run.Process.Wait()
		}
	}()

	clientCert, err := tls.LoadX509KeyPair(filepath.Join(dir, "client.crt"), filepath.Join(dir, "client.key"))
	if err != nil {
		t.Fatal(err)
	}
	authed := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, Certificates: []tls.Certificate{clientCert},
	}}}
	unauthed := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := authed.Get("https://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("mTLS server did not become healthy at %s\n%s", addr, output.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := unauthed.Get("https://" + addr + "/healthz"); err == nil {
		t.Fatal("request without client certificate unexpectedly succeeded")
	}
	metricsResp, err := authed.Get("https://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(metricsResp.Body)
	_ = metricsResp.Body.Close()
	if !strings.Contains(string(body), `myapp_tls_client_ca_expiry_timestamp_seconds{server="http"}`) {
		t.Fatalf("client CA expiry metric missing:\n%s", body)
	}
}
