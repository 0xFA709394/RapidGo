package scaffold

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestGeneratedProjectBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated project build in short mode")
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	env := append(os.Environ(),
		"GOCACHE=/tmp/rapidgo-gocache",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
	)
	tidy := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidy.Dir = dir
	tidy.Env = env
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("generated project tidy failed: %v\n%s", err, out)
	}
	cmd := exec.CommandContext(ctx, "go", "build", "./...")
	cmd.Dir = dir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated project build failed: %v\n%s", err, out)
	}
}
