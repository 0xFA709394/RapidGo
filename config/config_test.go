package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	cfg := Default()
	if !cfg.HTTP.Enabled || cfg.HTTP.Addr != ":8080" {
		t.Fatalf("unexpected http defaults: %+v", cfg.HTTP)
	}
	if cfg.DB.Driver != "sqlite" || cfg.MQ.Driver != "memory" {
		t.Fatalf("expected sqlite + memory defaults, got db=%s mq=%s", cfg.DB.Driver, cfg.MQ.Driver)
	}
	if cfg.JWT.TTL != 24*time.Hour {
		t.Fatalf("unexpected jwt ttl: %v", cfg.JWT.TTL)
	}
}

func TestLoadYAMLOverridesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
app:
  name: myapp
  env: prod
http:
  addr: ":9000"
  read_timeout: 3s
log:
  level: debug
db:
  driver: mysql
  dsn: "user:pass@tcp(127.0.0.1:3306)/x"
mq:
  driver: kafka
  brokers:
    - b1:9092
    - b2:9092
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.Name != "myapp" || cfg.App.Env != "prod" {
		t.Fatalf("app section not loaded: %+v", cfg.App)
	}
	if cfg.HTTP.Addr != ":9000" || cfg.HTTP.ReadTimeout != 3*time.Second {
		t.Fatalf("http section not loaded: %+v", cfg.HTTP)
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("log level not loaded")
	}
	if cfg.DB.Driver != "mysql" || cfg.DB.DSN != "user:pass@tcp(127.0.0.1:3306)/x" {
		t.Fatalf("db section not loaded: %+v", cfg.DB)
	}
	if len(cfg.MQ.Brokers) != 2 || cfg.MQ.Brokers[0] != "b1:9092" {
		t.Fatalf("mq brokers not loaded: %+v", cfg.MQ.Brokers)
	}
	// 未覆盖字段保持默认
	if cfg.HTTP.Enabled != true || cfg.JWT.TTL != 24*time.Hour {
		t.Fatalf("defaults lost after yaml load")
	}
}

func TestEnvOverride(t *testing.T) {
	t.Setenv("RAPIDGO_HTTP_ADDR", ":7777")
	t.Setenv("RAPIDGO_LOG_LEVEL", "warn")
	t.Setenv("RAPIDGO_DB_DRIVER", "postgres")
	t.Setenv("RAPIDGO_HTTP_READ_TIMEOUT", "250ms")
	t.Setenv("RAPIDGO_MQ_BROKERS", "a:9092, b:9092")
	t.Setenv("RAPIDGO_HTTP_ENABLED", "false")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != ":7777" {
		t.Fatalf("env addr not applied: %s", cfg.HTTP.Addr)
	}
	if cfg.Log.Level != "warn" {
		t.Fatalf("env log level not applied")
	}
	if cfg.DB.Driver != "postgres" {
		t.Fatalf("env db driver not applied")
	}
	if cfg.HTTP.ReadTimeout != 250*time.Millisecond {
		t.Fatalf("env duration not applied: %v", cfg.HTTP.ReadTimeout)
	}
	if len(cfg.MQ.Brokers) != 2 || cfg.MQ.Brokers[1] != "b:9092" {
		t.Fatalf("env brokers not applied: %v", cfg.MQ.Brokers)
	}
	if cfg.HTTP.Enabled != false {
		t.Fatalf("env bool not applied")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestRedisDriverSwitch(t *testing.T) {
	if cfg := Default(); cfg.Redis.Driver != "redisx" {
		t.Fatalf("default redis driver = %q", cfg.Redis.Driver)
	}
	path := filepath.Join(t.TempDir(), "redis.yaml")
	if err := os.WriteFile(path, []byte("redis:\n  enabled: true\n  driver: go-redis\n  addr: 127.0.0.1:6380\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Redis.Driver != "go-redis" || cfg.Redis.Addr != "127.0.0.1:6380" {
		t.Fatalf("redis = %+v", cfg.Redis)
	}
	t.Setenv("RAPIDGO_REDIS_DRIVER", "redisx")
	cfg, err = Load("")
	if err != nil || cfg.Redis.Driver != "redisx" {
		t.Fatalf("env redis driver = %+v %v", cfg.Redis, err)
	}
	bad := Default()
	bad.Redis.Enabled = true
	bad.Redis.Driver = "unknown"
	if err := bad.Validate(false); err == nil {
		t.Fatal("invalid redis driver should fail validation")
	}
}

func TestDBPoolDefaults(t *testing.T) {
	cfg := Default()
	if cfg.DB.MaxOpenConns != 20 || cfg.DB.MaxIdleConns != 5 {
		t.Fatalf("pool defaults = %d/%d", cfg.DB.MaxOpenConns, cfg.DB.MaxIdleConns)
	}
	if cfg.DB.ConnMaxLifetime != 30*time.Minute || cfg.DB.ConnMaxIdleTime != 5*time.Minute {
		t.Fatalf("lifetime defaults = %v/%v", cfg.DB.ConnMaxLifetime, cfg.DB.ConnMaxIdleTime)
	}
}

func TestRedisPoolDefaults(t *testing.T) {
	cfg := Default()
	if cfg.Redis.PoolSize != 10 || cfg.Redis.DialTimeout != 5*time.Second ||
		cfg.Redis.ReadTimeout != 5*time.Second || cfg.Redis.WriteTimeout != 5*time.Second ||
		cfg.Redis.IdleCheckInterval != 30*time.Second {
		t.Fatalf("redis defaults = %+v", cfg.Redis)
	}
}

func TestMQMessageLimitDefault(t *testing.T) {
	if cfg := Default(); cfg.MQ.MaxMessageBytes != 1<<20 {
		t.Fatalf("mq max message bytes = %d", cfg.MQ.MaxMessageBytes)
	}
}

func TestMQConsumerDefaults(t *testing.T) {
	cfg := Default().MQ
	if cfg.ConsumerConcurrency != 1 || cfg.RetryMaxAttempts != 5 ||
		cfg.RetryInitialBackoff != 100*time.Millisecond || cfg.RetryMaxBackoff != 5*time.Second {
		t.Fatalf("mq defaults = %+v", cfg)
	}
}

func TestApplyNestedEnv(t *testing.T) {
	t.Setenv("RAPIDGO_HTTP_TLS_CERT_FILE", "/etc/cert.pem")
	t.Setenv("RAPIDGO_HTTP_TLS_KEY_FILE", "/etc/key.pem")
	t.Setenv("RAPIDGO_HTTP_TLS_REQUIRE_CLIENT_CERT", "true")
	t.Setenv("RAPIDGO_MQ_KAFKA_SASL_MECHANISM", "plain")
	t.Setenv("RAPIDGO_MQ_KAFKA_SASL_USERNAME", "user")
	cfg := Default()
	applyEnv(cfg)
	if cfg.HTTP.TLS.CertFile != "/etc/cert.pem" || cfg.HTTP.TLS.KeyFile != "/etc/key.pem" || !cfg.HTTP.TLS.RequireClientCert {
		t.Fatalf("http tls env = %+v", cfg.HTTP.TLS)
	}
	if cfg.MQ.Kafka.SASL.Mechanism != "plain" || cfg.MQ.Kafka.SASL.Username != "user" {
		t.Fatalf("kafka sasl env = %+v", cfg.MQ.Kafka.SASL)
	}
}
