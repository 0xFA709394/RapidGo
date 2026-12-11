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

func TestGeneratedProjectServesTLS(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated TLS runtime test in short mode")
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
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	gen := exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
		"-keyout", keyPath, "-out", certPath, "-days", "1", "-subj", "/CN=localhost")
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate cert: %v\n%s", err, out)
	}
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
	newTLS := "  tls:\n    cert_file: \"" + certPath + "\"\n    key_file: \"" + keyPath + "\"\n    require_client_cert: false\n    min_version: \"1.2\""
	configText := strings.Replace(string(configBytes), oldTLS, newTLS, 1)
	if configText == string(configBytes) {
		t.Fatal("TLS config block not found")
	}
	if err := os.WriteFile(configPath, []byte(configText), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"GOCACHE=/tmp/rapidgo-gocache",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
	)
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	tidy.Env = env
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("tidy failed: %v\n%s", err, out)
	}
	binary := filepath.Join(dir, "server")
	build := exec.Command("go", "build", "-o", binary, "./cmd/server")
	build.Dir = dir
	build.Env = env
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	run := exec.Command(binary)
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
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get("https://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				metricsResp, err := client.Get("https://" + addr + "/metrics")
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(metricsResp.Body)
				_ = metricsResp.Body.Close()
				if !strings.Contains(string(body), `myapp_tls_certificate_expiry_timestamp_seconds{server="http"}`) {
					t.Fatalf("TLS expiry metric missing:\n%s", body)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("TLS server did not become healthy at %s\n%s", addr, output.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}
