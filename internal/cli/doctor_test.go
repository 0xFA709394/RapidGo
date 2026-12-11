package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
)

func TestDoctorFindsProductionRisks(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.App.Name = "app"
	findings := Doctor(cfg)
	var text strings.Builder
	for _, finding := range findings {
		text.WriteString(finding.Level + ": " + finding.Message + "\n")
	}
	for _, want := range []string{"jwt.secret 为空", "生产 CORS 为空", "未启用 TLS", "max_body_bytes"} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, text.String())
		}
	}
}

func TestDoctorTLSMismatch(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = "cert.pem"
	cfg.GRPC.Enabled = true
	cfg.GRPC.TLS.CertFile = "cert.pem"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "key_file") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected key_file error: %+v", findings)
	}
	grpcFound := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "grpc.tls") {
			grpcFound = true
		}
	}
	if !grpcFound {
		t.Fatalf("expected grpc tls error: %+v", findings)
	}
}

func TestDoctorJSON(t *testing.T) {
	data, err := DoctorJSON(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "[") || !strings.Contains(string(data), `"Level"`) {
		t.Fatalf("unexpected JSON: %s", data)
	}
}

func TestDoctorChecksFiles(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = "/definitely/missing/cert.pem"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "http.tls.cert_file 不存在") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing cert error: %+v", findings)
	}
}

func TestDoctorRejectsInvalidCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, []byte("not a cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = certPath
	cfg.HTTP.TLS.KeyFile = keyPath
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "证书/私钥无法加载") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected invalid cert error: %+v", findings)
	}
}

func writeSelfSigned(t *testing.T, certPath, keyPath string, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorRejectsExpiredCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	writeSelfSigned(t, certPath, keyPath, time.Now().Add(-time.Minute))
	cfg := config.Default()
	cfg.HTTP.TLS.CertFile = certPath
	cfg.HTTP.TLS.KeyFile = keyPath
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "证书已过期") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected expired cert error: %+v", findings)
	}
}

func TestDoctorRejectsExpiredCA(t *testing.T) {
	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.pem")
	writeSelfSigned(t, caPath, filepath.Join(dir, "ca.key"), time.Now().Add(-time.Minute))
	cfg := config.Default()
	cfg.HTTP.TLS.ClientCAFile = caPath
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "已过期") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected expired CA error: %+v", findings)
	}
}

func TestDoctorWarnsPlaintextCredentials(t *testing.T) {
	cfg := config.Default()
	cfg.Redis.Enabled = true
	cfg.Redis.Password = "secret"
	cfg.MQ.Driver = "kafka"
	cfg.MQ.Brokers = []string{"kafka:9092"}
	cfg.MQ.Kafka.SASL.Mechanism = "plain"
	cfg.MQ.Kafka.SASL.Username = "u"
	cfg.MQ.Kafka.SASL.Password = "p"
	findings := Doctor(cfg)
	var redisWarn, kafkaWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "Redis 配置了密码但未启用 TLS") {
			redisWarn = true
		}
		if strings.Contains(finding.Message, "Kafka SASL 凭据在未启用 TLS") {
			kafkaWarn = true
		}
	}
	if !redisWarn || !kafkaWarn {
		t.Fatalf("expected plaintext credential warnings: %+v", findings)
	}
}

func TestDoctorWarnsJWTTTL(t *testing.T) {
	cfg := config.Default()
	cfg.JWT.TTL = 48 * time.Hour
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "jwt.ttl 超过 24h") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected jwt ttl warning: %+v", findings)
	}
}

func TestDoctorChecksHTTPTimeouts(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.DrainDelay = 10 * time.Second
	cfg.HTTP.ShutdownTimeout = 5 * time.Second
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "drain_delay") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected drain/shutdown error: %+v", findings)
	}
}

func TestDoctorWarnsDBSettings(t *testing.T) {
	cfg := config.Default()
	cfg.DB.Enabled = true
	cfg.DB.DSN = "file:test.db"
	cfg.DB.MaxOpenConns = 0
	cfg.Redis.Enabled = true
	cfg.Redis.Addr = "localhost:6379"
	findings := Doctor(cfg)
	var dbWarn, redisWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "db.max_open_conns") {
			dbWarn = true
		}
		if strings.Contains(finding.Message, "redis.slow_query_threshold") {
			redisWarn = true
		}
	}
	if !dbWarn || !redisWarn {
		t.Fatalf("expected db/redis warnings: %+v", findings)
	}
}

func TestDoctorWarnsMQRetry(t *testing.T) {
	cfg := config.Default()
	cfg.MQ.Driver = "kafka"
	cfg.MQ.Brokers = []string{"kafka:9092"}
	cfg.MQ.ConsumerConcurrency = 0
	cfg.MQ.RetryMaxAttempts = 0
	findings := Doctor(cfg)
	var retryWarn, concurrencyWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "retry_max_attempts") {
			retryWarn = true
		}
		if strings.Contains(finding.Message, "consumer_concurrency") {
			concurrencyWarn = true
		}
	}
	if !retryWarn || !concurrencyWarn {
		t.Fatalf("expected MQ warnings: %+v", findings)
	}
}

func TestDoctorWarnsLocalDriversInProd(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.DB.Enabled = true
	cfg.DB.Driver = "sqlite"
	cfg.DB.DSN = "file:test.db"
	cfg.MQ.Driver = "memory"
	findings := Doctor(cfg)
	var sqliteWarn, memoryWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "生产使用 sqlite") {
			sqliteWarn = true
		}
		if strings.Contains(finding.Message, "生产使用进程内 memory") {
			memoryWarn = true
		}
	}
	if !sqliteWarn || !memoryWarn {
		t.Fatalf("expected local driver warnings: %+v", findings)
	}
}

func TestDoctorSanitizesAppName(t *testing.T) {
	cfg := config.Default()
	cfg.App.Name = "my-app"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "info" && strings.Contains(finding.Message, "my_app") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected sanitized app name info: %+v", findings)
	}
}

func TestDoctorWarnsProdDefaults(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.JWT.Issuer = "rapidgo"
	cfg.DB.Enabled = true
	cfg.DB.Driver = "postgres"
	cfg.DB.DSN = "postgres://x"
	cfg.DB.AutoMigrate = true
	findings := Doctor(cfg)
	var issuerWarn, migrateWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "jwt.issuer") {
			issuerWarn = true
		}
		if strings.Contains(finding.Message, "auto_migrate") {
			migrateWarn = true
		}
	}
	if !issuerWarn || !migrateWarn {
		t.Fatalf("expected prod default warnings: %+v", findings)
	}
}

func TestDoctorWarnsInsecureTLS(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.Redis.Enabled = true
	cfg.Redis.Addr = "redis:6379"
	cfg.Redis.TLS.Enabled = true
	cfg.Redis.TLS.InsecureSkipVerify = true
	cfg.MQ.Driver = "kafka"
	cfg.MQ.Brokers = []string{"kafka:9092"}
	cfg.MQ.Kafka.TLS.Enabled = true
	cfg.MQ.Kafka.TLS.InsecureSkipVerify = true
	findings := Doctor(cfg)
	var redisWarn, kafkaWarn bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "Redis TLS") && strings.Contains(finding.Message, "insecure") {
			redisWarn = true
		}
		if strings.Contains(finding.Message, "Kafka TLS") && strings.Contains(finding.Message, "insecure") {
			kafkaWarn = true
		}
	}
	if !redisWarn || !kafkaWarn {
		t.Fatalf("expected insecure TLS warnings: %+v", findings)
	}
}

func TestDoctorRejectsInvalidTimezone(t *testing.T) {
	cfg := config.Default()
	cfg.Cron.Enabled = true
	cfg.Cron.Timezone = "Mars/Olympus"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "cron.timezone") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected timezone error: %+v", findings)
	}
}

func TestDoctorRequiresListenAddr(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.Addr = ""
	cfg.GRPC.Enabled = true
	cfg.GRPC.Addr = ""
	findings := Doctor(cfg)
	var httpErr, grpcErr bool
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "http.addr") {
			httpErr = true
		}
		if finding.Level == "error" && strings.Contains(finding.Message, "grpc.addr") {
			grpcErr = true
		}
	}
	if !httpErr || !grpcErr {
		t.Fatalf("expected addr errors: %+v", findings)
	}
}

func TestDoctorWarnsMissingStaticDir(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.StaticDir = "/definitely/missing/static"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "warn" && strings.Contains(finding.Message, "static_dir") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected static_dir warning: %+v", findings)
	}
}

func TestDoctorWarnsMaxConns(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.Enabled = true
	cfg.HTTP.MaxConns = 0
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "http.max_conns") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected max_conns warning: %+v", findings)
	}
}

func TestDoctorWarnsGRPCReflection(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.GRPC.Enabled = true
	cfg.GRPC.Reflect = true
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "reflection") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected reflection warning: %+v", findings)
	}
}

func TestDoctorRejectsCommonJWTSecret(t *testing.T) {
	cfg := config.Default()
	cfg.JWT.Secret = "secret"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "常见弱值") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected weak secret error: %+v", findings)
	}
}

func TestDoctorWarnsAccessLog(t *testing.T) {
	cfg := config.Default()
	cfg.App.Env = "prod"
	cfg.HTTP.Enabled = true
	cfg.HTTP.AccessLog = false
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "access_log") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected access_log warning: %+v", findings)
	}
}

func TestDoctorWarnsTrustProxy(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.AccessLogTrustProxy = true
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "trust_proxy") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected trust_proxy warning: %+v", findings)
	}
}

func TestDoctorWarnsHeaderLimit(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.Enabled = true
	cfg.HTTP.MaxHeaderBytes = 0
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if strings.Contains(finding.Message, "max_header_bytes") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected max_header_bytes warning: %+v", findings)
	}
}

func TestDoctorRejectsHeaderInjection(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.StaticCacheControl = "public\r\nX-Evil: 1"
	findings := Doctor(cfg)
	found := false
	for _, finding := range findings {
		if finding.Level == "error" && strings.Contains(finding.Message, "static_cache_control") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected header injection error: %+v", findings)
	}
}
