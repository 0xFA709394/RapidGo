package cli

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/metrics"
)

// Finding 是 doctor 的一条检查结果。
type Finding struct {
	Level   string
	Message string
}

// Doctor 检查生产配置的常见风险，返回可读发现。
func Doctor(cfg *config.Config) []Finding {
	var out []Finding
	add := func(level, message string) { out = append(out, Finding{Level: level, Message: message}) }
	checkFile := func(label, path string) {
		if path == "" {
			return
		}
		if _, err := os.Stat(path); err != nil {
			add("error", label+" 不存在: "+path)
		}
	}
	checkCertKey := func(label, certPath, keyPath string) {
		if certPath == "" || keyPath == "" {
			return
		}
		pair, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			add("error", label+" 证书/私钥无法加载: "+err.Error())
			return
		}
		if len(pair.Certificate) == 0 {
			add("error", label+" 证书链为空")
			return
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			add("error", label+" 证书无法解析: "+err.Error())
			return
		}
		now := time.Now()
		if now.After(leaf.NotAfter) {
			add("error", label+" 证书已过期: "+leaf.NotAfter.Format(time.RFC3339))
		} else if leaf.NotAfter.Sub(now) < 30*24*time.Hour {
			add("warn", label+" 证书将在 30 天内过期: "+leaf.NotAfter.Format(time.RFC3339))
		}
		if now.Before(leaf.NotBefore) {
			add("error", label+" 证书尚未生效: "+leaf.NotBefore.Format(time.RFC3339))
		}
	}
	checkCA := func(label, path string) {
		if path == "" {
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			add("error", label+" 无法读取: "+err.Error())
			return
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			add("error", label+" 不含有效证书: "+path)
			return
		}
		rest := data
		var earliest time.Time
		for {
			block, remaining := pem.Decode(rest)
			if block == nil {
				break
			}
			rest = remaining
			if block.Type != "CERTIFICATE" {
				continue
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				continue
			}
			if earliest.IsZero() || cert.NotAfter.Before(earliest) {
				earliest = cert.NotAfter
			}
		}
		if earliest.IsZero() {
			return
		}
		now := time.Now()
		if now.After(earliest) {
			add("error", label+" 已过期: "+earliest.Format(time.RFC3339))
		} else if earliest.Sub(now) < 30*24*time.Hour {
			add("warn", label+" 将在 30 天内过期: "+earliest.Format(time.RFC3339))
		}
	}
	prod := cfg.App.Env == "prod"

	if cfg.App.Name == "" {
		add("error", "app.name 为空")
	} else if metrics.SanitizeNamespace(cfg.App.Name) != cfg.App.Name {
		add("info", "app.name 含非法指标字符，将规范化为 "+metrics.SanitizeNamespace(cfg.App.Name))
	}
	if cfg.JWT.Secret == "" {
		add("error", "jwt.secret 为空（生产环境必须配置）")
	} else {
		if len(cfg.JWT.Secret) < 32 {
			add("warn", "jwt.secret 少于 32 字节，建议使用高熵密钥")
		}
		switch strings.ToLower(cfg.JWT.Secret) {
		case "secret", "changeme", "password", "rapidgo", "123456":
			add("error", "jwt.secret 使用了常见弱值")
		}
	}
	if cfg.JWT.Issuer == "" {
		add("warn", "jwt.issuer 为空，建议设置以便审计")
	} else if prod && cfg.JWT.Issuer == "rapidgo" {
		add("warn", "生产 jwt.issuer 仍是默认 rapidgo，建议改为业务标识")
	}
	if cfg.JWT.TTL > 24*time.Hour {
		add("warn", "jwt.ttl 超过 24h，建议缩短 Access Token 有效期")
	}
	if cfg.JWT.TTL > 0 && cfg.JWT.TTL < 5*time.Minute {
		add("warn", "jwt.ttl 少于 5m，可能导致频繁重新登录")
	}
	if prod && cfg.HTTP.Enabled && cfg.HTTP.TLS.CertFile == "" {
		add("warn", "生产 HTTP 未启用 TLS；若由网关终止 TLS 可忽略")
	}
	checkFile("http.tls.cert_file", cfg.HTTP.TLS.CertFile)
	checkFile("http.tls.key_file", cfg.HTTP.TLS.KeyFile)
	checkFile("http.tls.client_ca_file", cfg.HTTP.TLS.ClientCAFile)
	checkCertKey("http", cfg.HTTP.TLS.CertFile, cfg.HTTP.TLS.KeyFile)
	checkCA("http.tls.client_ca_file", cfg.HTTP.TLS.ClientCAFile)
	if cfg.HTTP.TLS.CertFile != "" && cfg.HTTP.TLS.KeyFile == "" {
		add("error", "http.tls.cert_file 已配置但 key_file 为空")
	}
	if cfg.HTTP.TLS.RequireClientCert && cfg.HTTP.TLS.ClientCAFile == "" {
		add("error", "require_client_cert 需要 client_ca_file")
	}
	checkFile("grpc.tls.cert_file", cfg.GRPC.TLS.CertFile)
	checkFile("grpc.tls.key_file", cfg.GRPC.TLS.KeyFile)
	checkFile("grpc.tls.client_ca_file", cfg.GRPC.TLS.ClientCAFile)
	checkCertKey("grpc", cfg.GRPC.TLS.CertFile, cfg.GRPC.TLS.KeyFile)
	checkCA("grpc.tls.client_ca_file", cfg.GRPC.TLS.ClientCAFile)
	if cfg.GRPC.Enabled && cfg.GRPC.TLS.CertFile != "" && cfg.GRPC.TLS.KeyFile == "" {
		add("error", "grpc.tls.cert_file 已配置但 key_file 为空")
	}
	if cfg.GRPC.Enabled && cfg.GRPC.TLS.RequireClientCert && cfg.GRPC.TLS.ClientCAFile == "" {
		add("error", "grpc require_client_cert 需要 client_ca_file")
	}
	if prod && len(cfg.HTTP.CORSAllowOrigins) == 0 {
		add("warn", "生产 CORS 为空（反射任意 Origin），建议配置白名单")
	}
	for _, origin := range cfg.HTTP.CORSAllowOrigins {
		if origin == "*" {
			add("warn", "CORS 配置了 *，确认是否需要凭据与白名单")
		}
	}
	if cfg.HTTP.PprofEnabled {
		add("warn", "pprof 已启用，仅应暴露在内网或临时排查")
	}
	if strings.ContainsAny(cfg.HTTP.StaticCacheControl, "\r\n") {
		add("error", "http.static_cache_control 含换行符")
	}
	if cfg.HTTP.StaticDir != "" {
		if info, err := os.Stat(cfg.HTTP.StaticDir); err != nil || !info.IsDir() {
			add("warn", "http.static_dir 不存在或不是目录: "+cfg.HTTP.StaticDir)
		}
	}
	if prod && !cfg.HTTP.MetricsEnabled {
		add("warn", "生产未启用 /metrics")
	}
	if prod && cfg.HTTP.Enabled && !cfg.HTTP.AccessLog {
		add("warn", "生产未启用 HTTP access_log")
	}
	if cfg.HTTP.AccessLogTrustProxy {
		add("warn", "access_log_trust_proxy 已开启，确认只有可信反向代理可访问服务")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.Addr == "" {
		add("error", "http.addr 为空")
	}
	if cfg.GRPC.Enabled && cfg.GRPC.Addr == "" {
		add("error", "grpc.addr 为空")
	}
	if prod && cfg.GRPC.Enabled && cfg.GRPC.Reflect {
		add("warn", "生产启用 gRPC reflection，可能暴露全部方法")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.ReadHeaderTimeout == 0 {
		add("warn", "read_header_timeout 为 0，使用默认 10s；建议显式配置")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.MaxHeaderBytes == 0 {
		add("warn", "http.max_header_bytes 为 0，使用默认 1 MiB")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.ReadTimeout == 0 {
		add("warn", "http.read_timeout 为 0，建议设置请求读超时")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.WriteTimeout == 0 {
		add("warn", "http.write_timeout 为 0，建议设置响应写超时")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.ShutdownTimeout == 0 {
		add("warn", "http.shutdown_timeout 为 0，使用默认 5s")
	}
	if cfg.HTTP.ShutdownTimeout > 0 && cfg.HTTP.DrainDelay > cfg.HTTP.ShutdownTimeout {
		add("error", "http.drain_delay 大于 shutdown_timeout，停机可能无法排空")
	}
	if cfg.DB.Enabled && cfg.DB.DSN == "" {
		add("error", "db.dsn 为空")
	}
	if prod && cfg.DB.Enabled && cfg.DB.Driver == "sqlite" {
		add("warn", "生产使用 sqlite，注意单机/备份/并发限制")
	}
	if prod && cfg.DB.Enabled && cfg.DB.AutoMigrate {
		add("warn", "生产开启 db.auto_migrate，建议使用显式迁移流程")
	}
	if cfg.DB.Enabled && cfg.DB.MaxOpenConns == 0 {
		add("warn", "db.max_open_conns 为 0（不限制），建议按数据库容量设置")
	}
	if cfg.DB.Enabled && cfg.DB.SlowQueryThreshold == 0 {
		add("warn", "db.slow_query_threshold 为 0（关闭），建议设置慢查询阈值")
	}
	if cfg.Redis.Enabled && cfg.Redis.Addr == "" {
		add("error", "redis.addr 为空")
	}
	if cfg.Redis.Enabled && cfg.Redis.PoolSize == 0 {
		add("warn", "redis.pool_size 为 0，使用默认 10")
	}
	if cfg.Redis.Enabled && cfg.Redis.SlowQueryThreshold == 0 {
		add("warn", "redis.slow_query_threshold 为 0（关闭），建议设置慢命令阈值")
	}
	if cfg.Redis.Enabled && prod && !cfg.Redis.TLS.Enabled {
		add("warn", "生产 Redis 未启用 TLS")
	}
	if cfg.Redis.Enabled && cfg.Redis.Password != "" && !cfg.Redis.TLS.Enabled {
		add("warn", "Redis 配置了密码但未启用 TLS，凭据可能明文传输")
	}
	if prod && cfg.Redis.TLS.Enabled && cfg.Redis.TLS.InsecureSkipVerify {
		add("warn", "生产 Redis TLS 开启 insecure_skip_verify，存在中间人风险")
	}
	checkFile("redis.tls.ca_file", cfg.Redis.TLS.CAFile)
	checkFile("redis.tls.cert_file", cfg.Redis.TLS.CertFile)
	checkFile("redis.tls.key_file", cfg.Redis.TLS.KeyFile)
	checkCA("redis.tls.ca_file", cfg.Redis.TLS.CAFile)
	checkCertKey("redis", cfg.Redis.TLS.CertFile, cfg.Redis.TLS.KeyFile)
	if cfg.Redis.Enabled && cfg.Redis.TLS.CertFile != "" && cfg.Redis.TLS.KeyFile == "" {
		add("error", "redis.tls.cert_file 已配置但 key_file 为空")
	}
	if prod && cfg.MQ.Driver == "memory" {
		add("warn", "生产使用进程内 memory 总线，重启会丢失消息")
	}
	if cfg.MQ.Driver == "kafka" {
		if len(cfg.MQ.Brokers) == 0 {
			add("error", "mq.brokers 为空")
		}
		if !cfg.MQ.Kafka.TLS.Enabled && cfg.MQ.Kafka.SASL.Mechanism == "" {
			add("warn", "Kafka 未启用 TLS/SASL")
		}
		if cfg.MQ.Kafka.SASL.Mechanism != "" && !cfg.MQ.Kafka.TLS.Enabled {
			add("warn", "Kafka SASL 凭据在未启用 TLS 的连接上传输")
		}
		if prod && cfg.MQ.Kafka.TLS.Enabled && cfg.MQ.Kafka.TLS.InsecureSkipVerify {
			add("warn", "生产 Kafka TLS 开启 insecure_skip_verify，存在中间人风险")
		}
		if cfg.MQ.Kafka.SASL.Mechanism != "" && (cfg.MQ.Kafka.SASL.Username == "" || cfg.MQ.Kafka.SASL.Password == "") {
			add("error", "Kafka SASL 缺少 username/password")
		}
		checkFile("mq.kafka.tls.ca_file", cfg.MQ.Kafka.TLS.CAFile)
		checkFile("mq.kafka.tls.cert_file", cfg.MQ.Kafka.TLS.CertFile)
		checkFile("mq.kafka.tls.key_file", cfg.MQ.Kafka.TLS.KeyFile)
		checkCA("mq.kafka.tls.ca_file", cfg.MQ.Kafka.TLS.CAFile)
		checkCertKey("mq.kafka", cfg.MQ.Kafka.TLS.CertFile, cfg.MQ.Kafka.TLS.KeyFile)
		if cfg.MQ.Kafka.TLS.CertFile != "" && cfg.MQ.Kafka.TLS.KeyFile == "" {
			add("error", "kafka.tls.cert_file 已配置但 key_file 为空")
		}
		if cfg.MQ.DeadLetterTopic == "" {
			add("warn", "未配置 mq.dead_letter_topic")
		}
		if cfg.MQ.ConsumerConcurrency <= 0 {
			add("warn", "mq.consumer_concurrency <= 0，使用默认 1")
		}
		if cfg.MQ.RetryMaxAttempts <= 0 {
			add("warn", "mq.retry_max_attempts <= 0，使用默认 5")
		}
	}
	if cfg.Cron.Enabled && cfg.Cron.Timezone != "" {
		if _, err := time.LoadLocation(cfg.Cron.Timezone); err != nil {
			add("error", "cron.timezone 无效: "+cfg.Cron.Timezone)
		}
	}
	if cfg.HTTP.MaxBodyBytes == 0 {
		add("warn", "http.max_body_bytes 为 0（不限制），建议设置上限")
	}
	if cfg.HTTP.MaxInflight == 0 {
		add("warn", "http.max_inflight_requests 为 0（不限制），建议按容量设置")
	}
	if cfg.HTTP.Enabled && cfg.HTTP.MaxConns == 0 {
		add("warn", "http.max_conns 为 0（不限制），建议按容量设置")
	}
	if cfg.Log.Output != "" && cfg.Log.Output != "stdout" && cfg.Log.Output != "stderr" {
		if _, err := os.Stat(filepath.Dir(cfg.Log.Output)); err != nil {
			add("warn", "log.output 目录不存在: "+filepath.Dir(cfg.Log.Output))
		}
	}
	return out
}

// DoctorJSON 以 JSON 输出检查结果，便于 CI 集成。
func DoctorJSON(cfg *config.Config) ([]byte, error) {
	return json.MarshalIndent(Doctor(cfg), "", "  ")
}

// NewDoctorCmd 创建 `rapidgo doctor` 命令。
func NewDoctorCmd() *Command {
	cfgPath := "configs/config.yaml"
	format := "text"
	cmd := &Command{
		Use:   "doctor",
		Short: "检查配置的生产风险",
		RunE: func(_ *Command, _ []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			findings := Doctor(cfg)
			errors := 0
			for _, finding := range findings {
				if finding.Level == "error" {
					errors++
				}
			}
			if format == "json" {
				data, err := json.MarshalIndent(findings, "", "  ")
				if err != nil {
					return err
				}
				fmt.Println(string(data))
			} else {
				for _, finding := range findings {
					fmt.Printf("[%s] %s\n", strings.ToUpper(finding.Level), finding.Message)
				}
				if len(findings) == 0 {
					fmt.Println("OK: 未发现明显风险")
				}
			}
			if errors > 0 {
				return fmt.Errorf("发现 %d 个配置错误", errors)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", cfgPath, "配置文件路径")
	cmd.Flags().StringVar(&format, "format", format, "输出格式 text|json")
	return cmd
}
