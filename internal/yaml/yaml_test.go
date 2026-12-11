package yaml

import (
	"testing"
	"time"
)

type testConfig struct {
	App struct {
		Name string `yaml:"name"`
		Env  string `yaml:"env"`
	} `yaml:"app"`
	HTTP struct {
		Addr        string        `yaml:"addr"`
		ReadTimeout time.Duration `yaml:"read_timeout"`
	} `yaml:"http"`
	Brokers []string          `yaml:"brokers"`
	Labels  map[string]string `yaml:"labels"`
}

func TestUnmarshalSubset(t *testing.T) {
	data := []byte(`
app:
  name: "demo"
  env: prod
http:
  addr: ":9000"
  read_timeout: 3s
brokers:
  - b1:9092
  - "b2:9092"
labels: {region: cn, tier: api}
`)
	var cfg testConfig
	if err := Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.App.Name != "demo" || cfg.App.Env != "prod" || cfg.HTTP.Addr != ":9000" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.HTTP.ReadTimeout != 3*time.Second {
		t.Fatalf("duration = %v", cfg.HTTP.ReadTimeout)
	}
	if len(cfg.Brokers) != 2 || cfg.Brokers[1] != "b2:9092" || cfg.Labels["region"] != "cn" {
		t.Fatalf("brokers/labels = %+v %+v", cfg.Brokers, cfg.Labels)
	}
}

func TestUnmarshalSequenceAndError(t *testing.T) {
	var values []struct {
		Key     string `yaml:"key"`
		Enabled bool   `yaml:"enabled"`
	}
	if err := Unmarshal([]byte("- key: a\n  enabled: true\n- key: b\n  enabled: false\n"), &values); err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 || !values[0].Enabled || values[1].Key != "b" {
		t.Fatalf("values = %+v", values)
	}
	if err := Unmarshal([]byte("invalid: [yaml"), &values); err == nil {
		t.Fatal("expected invalid yaml error")
	}
}
