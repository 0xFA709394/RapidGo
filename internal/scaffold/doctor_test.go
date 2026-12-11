package scaffold_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/internal/cli"
	"github.com/rapidgo/rapidgo/internal/scaffold"
)

func TestGeneratedProjectPassesDoctorErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "myapp")
	if err := scaffold.CreateProject(dir, scaffold.ProjectData{
		Name: "myapp", Module: "example.com/myapp", Framework: "github.com/rapidgo/rapidgo",
		FrameworkRel: "../rapidgo", GoVersion: "1.27",
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, "configs/config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.JWT.Secret = strings.Repeat("x", 32)
	cfg.App.Env = "prod"
	for _, finding := range cli.Doctor(cfg) {
		if finding.Level == "error" {
			t.Fatalf("generated config has doctor error: %s", finding.Message)
		}
	}
}
