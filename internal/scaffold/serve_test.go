package scaffold

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestGeneratedProjectServesHealth(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated project runtime test in short mode")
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := exec.CommandContext(ctx, binary)
	run.Dir = dir
	run.Env = append(env, "RAPIDGO_HTTP_ADDR="+addr, "RAPIDGO_APP_ENV=test")
	output := &writer{}
	run.Stderr = output
	run.Stdout = output
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if run.Process != nil {
			_ = run.Process.Kill()
			_, _ = run.Process.Wait()
		}
	}()

	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not become healthy at %s\n%s", addr, output.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type writer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *writer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
