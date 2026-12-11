package config

import (
	"strings"
	"testing"
	"time"
)

func devConfig() *Config {
	return Default()
}

func TestValidateDevPasses(t *testing.T) {
	if err := devConfig().Validate(false); err != nil {
		t.Fatalf("dev default should pass: %v", err)
	}
}

func TestValidateStrictRequiresJWT(t *testing.T) {
	cfg := devConfig()
	cfg.App.Env = "prod"
	err := cfg.Validate(true)
	if err == nil {
		t.Fatal("prod without jwt.secret should fail")
	}
	if !strings.Contains(err.Error(), "jwt.secret") {
		t.Fatalf("should mention jwt.secret: %v", err)
	}
}

func TestValidateStrictIMQueryAuth(t *testing.T) {
	cfg := devConfig()
	cfg.JWT.Secret = "x"
	cfg.IM.Enabled = true
	cfg.IM.AuthMode = "query"
	err := cfg.Validate(true)
	if err == nil || !strings.Contains(err.Error(), "auth_mode") {
		t.Fatalf("prod query auth should be rejected: %v", err)
	}
}

func TestValidateKafkaBrokers(t *testing.T) {
	cfg := devConfig()
	cfg.MQ.Driver = "kafka"
	err := cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "brokers") {
		t.Fatalf("kafka without brokers should fail: %v", err)
	}
	cfg.MQ.Brokers = []string{"b:9092"}
	if err := cfg.Validate(false); err != nil {
		t.Fatalf("kafka with brokers should pass: %v", err)
	}
}

func TestValidateTLSAndTrace(t *testing.T) {
	cfg := devConfig()
	cfg.HTTP.TLS.CertFile = "/tmp/cert.pem"
	err := cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "cert_file") {
		t.Fatalf("partial tls should fail: %v", err)
	}

	cfg.HTTP.TLS.KeyFile = "/tmp/key.pem"
	cfg.Trace.Enabled = true
	err = cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "trace.endpoint") {
		t.Fatalf("trace without endpoint should fail: %v", err)
	}
}

func TestValidateBadEnum(t *testing.T) {
	cfg := devConfig()
	cfg.App.Env = "staging9"
	cfg.Log.Format = "xml"
	err := cfg.Validate(false)
	if err == nil {
		t.Fatal("bad enums should fail")
	}
	if !strings.Contains(err.Error(), "app.env") || !strings.Contains(err.Error(), "log.format") {
		t.Fatalf("should mention both fields: %v", err)
	}
}

func TestValidateSlowQueryDefault(t *testing.T) {
	cfg := devConfig()
	if cfg.DB.SlowQueryThreshold != 200*time.Millisecond {
		t.Fatalf("slow query default: %v", cfg.DB.SlowQueryThreshold)
	}
	if cfg.IM.MsgRate != 10 || cfg.HTTP.MetricsEnabled != true {
		t.Fatalf("new defaults not set: %+v %+v", cfg.IM, cfg.HTTP)
	}
}

func TestValidateHTTPServerHardening(t *testing.T) {
	cfg := devConfig()
	cfg.HTTP.ReadHeaderTimeout = -time.Second
	cfg.HTTP.MaxHeaderBytes = -1
	cfg.HTTP.MaxInflight = -1
	cfg.HTTP.MaxBodyBytes = -1
	cfg.HTTP.MaxConns = -1
	cfg.HTTP.TLS.MinVersion = "1.1"
	err := cfg.Validate(false)
	if err == nil {
		t.Fatal("invalid hardening settings should fail")
	}
	for _, want := range []string{"read_header_timeout", "max_header_bytes", "max_inflight_requests", "max_body_bytes", "max_conns", "min_version"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %v", want, err)
		}
	}
}

func TestValidateGRPCLimits(t *testing.T) {
	cfg := devConfig()
	cfg.GRPC.Enabled = true
	cfg.GRPC.MaxRecvMsgSize = -1
	cfg.GRPC.MaxConns = -1
	cfg.GRPC.KeepaliveTime = -time.Second
	err := cfg.Validate(false)
	if err == nil {
		t.Fatal("negative grpc limits should fail")
	}
	for _, want := range []string{"max_recv_msg_size", "max_conns", "keepalive"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %v", want, err)
		}
	}
}

func TestValidateDBPool(t *testing.T) {
	cfg := devConfig()
	cfg.DB.MaxOpenConns = -1
	cfg.DB.ConnMaxIdleTime = -time.Second
	err := cfg.Validate(false)
	if err == nil {
		t.Fatal("negative pool settings should fail")
	}
	for _, want := range []string{"max_open_conns", "conn_max_idle_time"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %v", want, err)
		}
	}
}

func TestValidateRedisPoolTimeouts(t *testing.T) {
	cfg := devConfig()
	cfg.Redis.Enabled = true
	cfg.Redis.PoolSize = -1
	cfg.Redis.ReadTimeout = -time.Second
	cfg.Redis.IdleCheckInterval = -time.Second
	err := cfg.Validate(false)
	if err == nil {
		t.Fatal("negative redis pool/timeouts should fail")
	}
	for _, want := range []string{"pool_size", "timeout"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %v", want, err)
		}
	}
}

func TestValidateMQMessageLimit(t *testing.T) {
	cfg := devConfig()
	cfg.MQ.MaxMessageBytes = -1
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "max_message_bytes") {
		t.Fatalf("negative mq message limit error = %v", err)
	}
}

func TestValidateMQConsumerConfig(t *testing.T) {
	cfg := devConfig()
	cfg.MQ.ConsumerConcurrency = -1
	cfg.MQ.RetryMaxAttempts = -1
	err := cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "consumer_concurrency") {
		t.Fatalf("negative mq consumer config error = %v", err)
	}
}

func TestValidateRedisTLS(t *testing.T) {
	cfg := devConfig()
	cfg.Redis.Enabled = true
	cfg.Redis.TLS.CertFile = "/tmp/client.pem"
	err := cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "redis.tls") {
		t.Fatalf("partial redis tls error = %v", err)
	}
	cfg.Redis.TLS.KeyFile = "/tmp/client.key"
	cfg.Redis.TLS.MinVersion = "1.1"
	err = cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "min_version") {
		t.Fatalf("invalid redis tls min version error = %v", err)
	}
}

func TestValidateKafkaSecurity(t *testing.T) {
	cfg := devConfig()
	cfg.MQ.Driver = "kafka"
	cfg.MQ.Brokers = []string{"b:9092"}
	cfg.MQ.Kafka.TLS.CertFile = "/tmp/client.pem"
	err := cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "kafka.tls") {
		t.Fatalf("partial kafka tls error = %v", err)
	}
	cfg.MQ.Kafka.TLS.KeyFile = "/tmp/client.key"
	cfg.MQ.Kafka.TLS.MinVersion = "1.1"
	cfg.MQ.Kafka.SASL.Mechanism = "invalid"
	err = cfg.Validate(false)
	if err == nil || !strings.Contains(err.Error(), "min_version") || !strings.Contains(err.Error(), "sasl.mechanism") {
		t.Fatalf("invalid kafka security error = %v", err)
	}
	cfg.MQ.Kafka.TLS.MinVersion = "1.2"
	cfg.MQ.Kafka.SASL.Mechanism = "plain"
	cfg.MQ.Kafka.SASL.Username = "u"
	cfg.MQ.Kafka.SASL.Password = "p"
	if err := cfg.Validate(false); err != nil {
		t.Fatalf("valid kafka security should pass: %v", err)
	}
}

func TestValidateHTTPMTLS(t *testing.T) {
	cfg := devConfig()
	cfg.HTTP.TLS.RequireClientCert = true
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "require_client_cert") {
		t.Fatalf("require client cert error = %v", err)
	}
	cfg.HTTP.TLS.ClientCAFile = "/tmp/ca.pem"
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "client_ca_file") {
		t.Fatalf("client ca without server cert error = %v", err)
	}
}
