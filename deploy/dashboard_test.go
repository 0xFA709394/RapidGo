package deploy_test

import (
	"encoding/json"
	"os"
	"testing"
)

func TestDashboardShape(t *testing.T) {
	data, err := os.ReadFile("grafana-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Title  string `json:"title"`
		Panels []struct {
			Title      string            `json:"title"`
			Type       string            `json:"type"`
			GridPos    map[string]int    `json:"gridPos"`
			Targets    []json.RawMessage `json:"targets"`
			Datasource json.RawMessage   `json:"datasource"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(data, &dashboard); err != nil {
		t.Fatal(err)
	}
	if dashboard.Title == "" || len(dashboard.Panels) == 0 {
		t.Fatal("empty dashboard")
	}
	titles := map[string]bool{}
	for _, panel := range dashboard.Panels {
		if panel.Title == "" || panel.Type == "" || len(panel.Targets) == 0 {
			t.Fatalf("incomplete panel: %+v", panel)
		}
		if titles[panel.Title] {
			t.Fatalf("duplicate panel title: %s", panel.Title)
		}
		titles[panel.Title] = true
		if panel.GridPos == nil || panel.GridPos["w"] == 0 || panel.GridPos["h"] == 0 {
			t.Fatalf("panel %s has no grid position", panel.Title)
		}
		if len(panel.Datasource) == 0 {
			t.Fatalf("panel %s has no datasource", panel.Title)
		}
	}
}
