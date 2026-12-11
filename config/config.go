// Package config 提供框架统一配置：默认值 -> YAML 文件 -> 环境变量三层叠加。
//
// 环境变量规则：RAPIDGO_<段名>_<字段名>（全大写，与 yaml tag 对应），
// 例如 RAPIDGO_HTTP_ADDR、RAPIDGO_LOG_LEVEL、RAPIDGO_MQ_BROKERS（逗号分隔）。
package config

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/internal/yaml"
)

// Config 框架全量配置。各段对应一个组件；Enabled=false 的组件不装配。
type Config struct {
	App   App   `yaml:"app"`
	HTTP  HTTP  `yaml:"http"`
	GRPC  GRPC  `yaml:"grpc"`
	Log   Log   `yaml:"log"`
	DB    DB    `yaml:"db"`
	Redis Redis `yaml:"redis"`
	Cron  Cron  `yaml:"cron"`
	JWT   JWT   `yaml:"jwt"`
	MQ    MQ    `yaml:"mq"`
	IM    IM    `yaml:"im"`
	Trace Trace `yaml:"trace"`
}

// Validate 校验配置；strict=true（生产环境）时对安全相关项做强制检查。
// 返回错误列表聚合 error；nil 表示通过。
func (c *Config) Validate(strict bool) error {
	var errs []string
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Sprintf(format, args...))
	}

	if c.App.Name == "" {
		add("app.name 不能为空")
	}
	switch c.App.Env {
	case "dev", "test", "prod", "":
	default:
		add("app.env %q 不合法（dev|test|prod）", c.App.Env)
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error", "":
	default:
		add("log.level %q 不合法（debug|info|warn|error）", c.Log.Level)
	}
	switch c.Log.Format {
	case "console", "json", "":
	default:
		add("log.format %q 不合法（console|json）", c.Log.Format)
	}

	if c.HTTP.Enabled {
		if c.HTTP.Addr == "" {
			add("http.addr 不能为空")
		}
		if c.HTTP.DrainDelay < 0 {
			add("http.drain_delay 不能为负数")
		}
		if c.HTTP.ReadHeaderTimeout < 0 {
			add("http.read_header_timeout 不能为负数")
		}
		if c.HTTP.MaxHeaderBytes < 0 {
			add("http.max_header_bytes 不能为负数")
		}
		if c.HTTP.MaxInflight < 0 {
			add("http.max_inflight_requests 不能为负数")
		}
		if c.HTTP.MaxBodyBytes < 0 {
			add("http.max_body_bytes 不能为负数")
		}
		if c.HTTP.MaxConns < 0 {
			add("http.max_conns 不能为负数")
		}
		if (c.HTTP.TLS.CertFile == "") != (c.HTTP.TLS.KeyFile == "") {
			add("http.tls: cert_file 与 key_file 必须同时配置")
		}
		if c.HTTP.TLS.ClientCAFile != "" && (c.HTTP.TLS.CertFile == "" || c.HTTP.TLS.KeyFile == "") {
			add("http.tls: 配置 client_ca_file 时必须同时配置服务端证书")
		}
		if c.HTTP.TLS.RequireClientCert && c.HTTP.TLS.ClientCAFile == "" {
			add("http.tls: require_client_cert 需要 client_ca_file")
		}
		switch c.HTTP.TLS.MinVersion {
		case "", "1.2", "1.3":
		default:
			add("http.tls.min_version %q 不合法（1.2|1.3）", c.HTTP.TLS.MinVersion)
		}
	}

	if c.GRPC.Enabled {
		if c.GRPC.UnaryTimeout < 0 {
			add("grpc.unary_timeout 不能为负数")
		}
		if c.GRPC.MaxRecvMsgSize < 0 || c.GRPC.MaxSendMsgSize < 0 {
			add("grpc.max_recv_msg_size / max_send_msg_size 不能为负数")
		}
		if c.GRPC.MaxConns < 0 {
			add("grpc.max_conns 不能为负数")
		}
		if c.GRPC.KeepaliveTime < 0 || c.GRPC.KeepaliveTimeout < 0 || c.GRPC.MaxConnectionIdle < 0 || c.GRPC.MaxConnectionAge < 0 {
			add("grpc keepalive/connection 时间不能为负数")
		}
		if (c.GRPC.TLS.CertFile == "") != (c.GRPC.TLS.KeyFile == "") {
			add("grpc.tls: cert_file 与 key_file 必须同时配置")
		}
		if c.GRPC.TLS.ClientCAFile != "" && c.GRPC.TLS.CertFile == "" {
			add("grpc.tls: 配置 client_ca_file 时必须同时配置服务端证书")
		}
		if c.GRPC.TLS.RequireClientCert && c.GRPC.TLS.ClientCAFile == "" {
			add("grpc.tls: require_client_cert=true 时必须配置 client_ca_file")
		}
	}

	if c.DB.Enabled {
		if c.DB.MaxOpenConns < 0 || c.DB.MaxIdleConns < 0 {
			add("db.max_open_conns / max_idle_conns 不能为负数")
		}
		if c.DB.ConnMaxLifetime < 0 || c.DB.ConnMaxIdleTime < 0 {
			add("db.conn_max_lifetime / conn_max_idle_time 不能为负数")
		}
		switch c.DB.Driver {
		case "sqlite":
			if c.DB.DSN == "" {
				add("db.dsn 不能为空")
			}
		case "mysql", "postgres":
			if c.DB.DSN == "" {
				add("db.dsn 不能为空（driver=%s）", c.DB.Driver)
			}
		default:
			add("db.driver %q 不合法（sqlite|mysql|postgres）", c.DB.Driver)
		}
	}

	if c.Redis.Enabled {
		if c.Redis.Addr == "" {
			add("redis.addr 不能为空")
		}
		switch c.Redis.Driver {
		case "", "redisx", "go-redis":
		default:
			add("redis.driver %q 不合法（redisx|go-redis）", c.Redis.Driver)
		}
		if c.Redis.PoolSize < 0 || c.Redis.DialTimeout < 0 || c.Redis.ReadTimeout < 0 || c.Redis.WriteTimeout < 0 || c.Redis.IdleCheckInterval < 0 || c.Redis.SlowQueryThreshold < 0 || c.Redis.SlowLogMaxPerSecond < 0 {
			add("redis pool_size/timeout 不能为负数")
		}
		if (c.Redis.TLS.CertFile == "") != (c.Redis.TLS.KeyFile == "") {
			add("redis.tls: cert_file 与 key_file 必须同时配置")
		}
		switch c.Redis.TLS.MinVersion {
		case "", "1.2", "1.3":
		default:
			add("redis.tls.min_version %q 不合法（1.2|1.3）", c.Redis.TLS.MinVersion)
		}
	}

	if c.MQ.Driver == "kafka" && len(c.MQ.Brokers) == 0 {
		add("mq.driver=kafka 时 mq.brokers 不能为空")
	}
	if c.MQ.MaxMessageBytes < 0 {
		add("mq.max_message_bytes 不能为负数")
	}
	if c.MQ.ConsumerConcurrency < 0 || c.MQ.RetryMaxAttempts < 0 ||
		c.MQ.RetryInitialBackoff < 0 || c.MQ.RetryMaxBackoff < 0 {
		add("mq consumer_concurrency/retry 配置不能为负数")
	}
	if (c.MQ.Kafka.TLS.CertFile == "") != (c.MQ.Kafka.TLS.KeyFile == "") {
		add("mq.kafka.tls: cert_file 与 key_file 必须同时配置")
	}
	switch c.MQ.Kafka.TLS.MinVersion {
	case "", "1.2", "1.3":
	default:
		add("mq.kafka.tls.min_version %q 不合法（1.2|1.3）", c.MQ.Kafka.TLS.MinVersion)
	}
	switch c.MQ.Kafka.SASL.Mechanism {
	case "", "plain":
	default:
		add("mq.kafka.sasl.mechanism %q 不合法（当前支持 plain）", c.MQ.Kafka.SASL.Mechanism)
	}
	if c.MQ.Kafka.SASL.Mechanism != "" && (c.MQ.Kafka.SASL.Username == "" || c.MQ.Kafka.SASL.Password == "") {
		add("mq.kafka.sasl: username 与 password 必填")
	}

	if c.IM.Enabled {
		switch c.IM.AuthMode {
		case "query", "token", "":
		default:
			add("im.auth_mode %q 不合法（query|token）", c.IM.AuthMode)
		}
	}

	if c.Trace.Enabled && c.Trace.Endpoint == "" {
		add("trace.enabled=true 时 trace.endpoint 不能为空")
	}

	// 生产环境强制项
	if strict {
		if c.JWT.Secret == "" && (c.HTTP.Enabled || c.IM.Enabled) {
			add("生产环境必须配置 jwt.secret（建议通过 RAPIDGO_JWT_SECRET 环境变量注入）")
		}
		if c.IM.Enabled && c.IM.AuthMode == "query" {
			add("生产环境 im.auth_mode=query 不安全（任何人可伪造 uid），请配置鉴权器并使用 token 模式")
		}
		if c.Log.Level == "debug" {
			add("生产环境不建议 log.level=debug")
		}
	}

	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("config: %d 项校验失败:\n  - %s", len(errs), strings.Join(errs, "\n  - "))
}

type App struct {
	Name string `yaml:"name"` // 应用名，用于日志与进程标识
	Env  string `yaml:"env"`  // dev|test|prod
}

type HTTP struct {
	Enabled             bool          `yaml:"enabled"`
	Addr                string        `yaml:"addr"`
	ReadTimeout         time.Duration `yaml:"read_timeout"`
	WriteTimeout        time.Duration `yaml:"write_timeout"`
	IdleTimeout         time.Duration `yaml:"idle_timeout"`
	ReadHeaderTimeout   time.Duration `yaml:"read_header_timeout"`   // 默认 10s，防 slowloris
	MaxHeaderBytes      int           `yaml:"max_header_bytes"`      // 默认 1 MiB
	MaxInflight         int           `yaml:"max_inflight_requests"` // 0=不限制；过载返回 503
	MaxBodyBytes        int64         `yaml:"max_body_bytes"`        // 0=不限制；全局请求体上限
	MaxConns            int           `yaml:"max_conns"`             // 0=不限制；最大同时连接数
	ShutdownTimeout     time.Duration `yaml:"shutdown_timeout"`
	DrainDelay          time.Duration `yaml:"drain_delay"`          // readiness 摘流后、关闭监听前的等待时间
	StaticDir           string        `yaml:"static_dir"`           // 静态文件目录，空则不启用
	StaticCacheControl  string        `yaml:"static_cache_control"` // 静态文件 Cache-Control；空则不设置
	CORSAllowOrigins    []string      `yaml:"cors_allow_origins"`   // 空=允许所有
	AccessLog           bool          `yaml:"access_log"`
	AccessLogTrustProxy bool          `yaml:"access_log_trust_proxy"` // 仅可信代理会清洗请求头时开启
	TLS                 TLS           `yaml:"tls"`
	PprofEnabled        bool          `yaml:"pprof_enabled"`   // /debug/pprof（仅内网/排查用）
	MetricsEnabled      bool          `yaml:"metrics_enabled"` // /metrics Prometheus 端点
}

type TLS struct {
	CertFile          string `yaml:"cert_file"`
	KeyFile           string `yaml:"key_file"`
	ClientCAFile      string `yaml:"client_ca_file"`
	RequireClientCert bool   `yaml:"require_client_cert"`
	MinVersion        string `yaml:"min_version"` // 1.2（默认）|1.3
}

type GRPC struct {
	Enabled              bool          `yaml:"enabled"`
	Addr                 string        `yaml:"addr"`
	Reflect              bool          `yaml:"reflect"`    // 注册 gRPC reflection（调试用）
	AuthToken            string        `yaml:"auth_token"` // 非空则校验 metadata token
	UnaryTimeout         time.Duration `yaml:"unary_timeout"`
	MaxRecvMsgSize       int           `yaml:"max_recv_msg_size"`      // 0=grpc 默认
	MaxSendMsgSize       int           `yaml:"max_send_msg_size"`      // 0=grpc 默认
	MaxConcurrentStreams uint32        `yaml:"max_concurrent_streams"` // 0=grpc 默认
	MaxConns             int           `yaml:"max_conns"`              // 0=不限制
	KeepaliveTime        time.Duration `yaml:"keepalive_time"`
	KeepaliveTimeout     time.Duration `yaml:"keepalive_timeout"`
	MaxConnectionIdle    time.Duration `yaml:"max_connection_idle"`
	MaxConnectionAge     time.Duration `yaml:"max_connection_age"`
	TLS                  GRPCTLS       `yaml:"tls"`
}

// GRPCTLS 配置 gRPC 服务端证书及可选客户端证书校验。
type GRPCTLS struct {
	CertFile          string `yaml:"cert_file"`
	KeyFile           string `yaml:"key_file"`
	ClientCAFile      string `yaml:"client_ca_file"`
	RequireClientCert bool   `yaml:"require_client_cert"`
}

type Log struct {
	Level      string `yaml:"level"`
	Format     string `yaml:"format"`      // console|json
	Output     string `yaml:"output"`      // stdout 或文件路径（自动轮转）
	MaxSizeMB  int    `yaml:"max_size_mb"` // 单文件上限 MB，默认 100
	MaxBackups int    `yaml:"max_backups"` // 保留历史文件数，默认 7
	MaxAgeDays int    `yaml:"max_age_days"`
	Compress   bool   `yaml:"compress"`
}

type DB struct {
	Enabled            bool          `yaml:"enabled"`
	Driver             string        `yaml:"driver"` // sqlite|mysql|postgres
	DSN                string        `yaml:"dsn"`
	MaxOpenConns       int           `yaml:"max_open_conns"`
	MaxIdleConns       int           `yaml:"max_idle_conns"`
	ConnMaxLifetime    time.Duration `yaml:"conn_max_lifetime"`
	ConnMaxIdleTime    time.Duration `yaml:"conn_max_idle_time"`
	AutoMigrate        bool          `yaml:"auto_migrate"`         // App 启动时自动建表
	SlowQueryThreshold time.Duration `yaml:"slow_query_threshold"` // 慢查询阈值，默认 200ms
}

type Redis struct {
	Enabled             bool          `yaml:"enabled"`
	Driver              string        `yaml:"driver"` // redisx（默认）| go-redis
	Addr                string        `yaml:"addr"`
	Password            string        `yaml:"password"`
	DB                  int           `yaml:"db"`
	PoolSize            int           `yaml:"pool_size"`           // 最多活跃连接数，默认 10
	DialTimeout         time.Duration `yaml:"dial_timeout"`        // 默认 5s
	ReadTimeout         time.Duration `yaml:"read_timeout"`        // 默认 5s
	WriteTimeout        time.Duration `yaml:"write_timeout"`       // 默认 5s
	IdleCheckInterval   time.Duration `yaml:"idle_check_interval"` // 空闲连接复用前 PING，默认 30s；0=关闭
	TLS                 RedisTLS      `yaml:"tls"`
	SlowQueryThreshold  time.Duration `yaml:"slow_query_threshold"`    // 慢命令阈值；0=关闭
	SlowLogMaxPerSecond int           `yaml:"slow_log_max_per_second"` // 每秒慢日志上限；0=不限制
}

// RedisTLS 配置 Redis 客户端 TLS。
type RedisTLS struct {
	Enabled            bool   `yaml:"enabled"`
	CAFile             string `yaml:"ca_file"`
	CertFile           string `yaml:"cert_file"`
	KeyFile            string `yaml:"key_file"`
	ServerName         string `yaml:"server_name"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify"`
	MinVersion         string `yaml:"min_version"` // 1.2（默认）|1.3
}

type Cron struct {
	Enabled  bool   `yaml:"enabled"`
	Timezone string `yaml:"timezone"` // IANA 时区名，空则本地时区
}

type JWT struct {
	Secret string        `yaml:"secret"`
	TTL    time.Duration `yaml:"ttl"`
	Issuer string        `yaml:"issuer"`
}

type MQ struct {
	Driver          string   `yaml:"driver"` // memory|kafka
	Brokers         []string `yaml:"brokers"`
	MaxMessageBytes int64    `yaml:"max_message_bytes"` // 单条消息上限，默认 1 MiB；0=不限制

	ConsumerConcurrency int           `yaml:"consumer_concurrency"` // 默认 1
	RetryMaxAttempts    int           `yaml:"retry_max_attempts"`   // 默认 5
	RetryInitialBackoff time.Duration `yaml:"retry_initial_backoff"`
	RetryMaxBackoff     time.Duration `yaml:"retry_max_backoff"`
	DeadLetterTopic     string        `yaml:"dead_letter_topic"`
	Kafka               KafkaConfig   `yaml:"kafka"`
}

// KafkaConfig 配置 Kafka TLS/SASL。
type KafkaConfig struct {
	TLS  KafkaTLS  `yaml:"tls"`
	SASL KafkaSASL `yaml:"sasl"`
}

type KafkaTLS struct {
	Enabled            bool   `yaml:"enabled"`
	CAFile             string `yaml:"ca_file"`
	CertFile           string `yaml:"cert_file"`
	KeyFile            string `yaml:"key_file"`
	ServerName         string `yaml:"server_name"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify"`
	MinVersion         string `yaml:"min_version"`
}

type KafkaSASL struct {
	Mechanism string `yaml:"mechanism"` // plain|scram-sha-256|scram-sha-512
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
}

type IM struct {
	Enabled           bool   `yaml:"enabled"`
	Path              string `yaml:"path"`                 // WebSocket 端点，默认 /im/ws
	History           bool   `yaml:"history"`              // 消息是否落库
	MaxHistoryPerRoom int    `yaml:"max_history_per_room"` // 拉取离线消息单房间上限
	AuthMode          string `yaml:"auth_mode"`            // query|token：query=调试用 uid 参数；token=header/query 携带 token 交由 Authenticator 校验
	MaxConns          int    `yaml:"max_conns"`            // 全局连接上限，0=不限
	MaxConnsPerUser   int    `yaml:"max_conns_per_user"`   // 单用户连接上限，0=不限
	MsgRate           int    `yaml:"msg_rate"`             // 单用户每秒上行消息上限，0=不限
	MaxRoomMembers    int    `yaml:"max_room_members"`     // 单房间成员上限，0=不限
}

type Trace struct {
	Enabled     bool    `yaml:"enabled"`
	Endpoint    string  `yaml:"endpoint"`     // OTLP gRPC 端点，如 localhost:4317
	SampleRatio float64 `yaml:"sample_ratio"` // 0-1，默认 1.0
	Insecure    bool    `yaml:"insecure"`     // OTLP 是否禁用 TLS，默认 true
}

// Default 返回内置默认配置：开箱即可运行（sqlite + memory MQ，HTTP 开、其余按需）。
func Default() *Config {
	return &Config{
		App: App{Name: "rapidgo-app", Env: "dev"},
		HTTP: HTTP{
			Enabled:           true,
			Addr:              ":8080",
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       60 * time.Second,
			ReadHeaderTimeout: 10 * time.Second,
			MaxHeaderBytes:    1 << 20,
			ShutdownTimeout:   5 * time.Second,
			AccessLog:         true,
			MetricsEnabled:    true,
		},
		GRPC: GRPC{Enabled: false, Addr: ":9090", Reflect: true},
		Log:  Log{Level: "info", Format: "console"},
		DB: DB{
			Enabled:            true,
			Driver:             "sqlite",
			DSN:                "./data/app.db",
			MaxOpenConns:       20,
			MaxIdleConns:       5,
			ConnMaxLifetime:    30 * time.Minute,
			ConnMaxIdleTime:    5 * time.Minute,
			AutoMigrate:        true,
			SlowQueryThreshold: 200 * time.Millisecond,
		},
		Redis: Redis{Enabled: false, Driver: "redisx", Addr: "127.0.0.1:6379", PoolSize: 10,
			DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleCheckInterval: 30 * time.Second},
		Cron: Cron{Enabled: false},
		JWT:  JWT{Secret: "", TTL: 24 * time.Hour, Issuer: "rapidgo"},
		MQ: MQ{Driver: "memory", MaxMessageBytes: 1 << 20, ConsumerConcurrency: 1,
			RetryMaxAttempts: 5, RetryInitialBackoff: 100 * time.Millisecond, RetryMaxBackoff: 5 * time.Second},
		IM:    IM{Enabled: false, Path: "/im/ws", History: true, MaxHistoryPerRoom: 200, AuthMode: "query", MsgRate: 10},
		Trace: Trace{SampleRatio: 1.0, Insecure: true},
	}
}

// Load 读取配置文件（path 为空则只取默认值）并叠加环境变量。
func Load(path string) (*Config, error) {
	if path == "" {
		return Parse(nil)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return cfg, nil
}

// Parse 从 YAML/JSON 字节解析配置并叠加环境变量，供远程配置源复用。
func Parse(data []byte) (*Config, error) {
	cfg := Default()
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("config: parse: %w", err)
		}
	}
	applyEnv(cfg)
	return cfg, nil
}

// applyEnv 按 RAPIDGO_<段>_<字段> 规则覆盖配置。
func applyEnv(cfg *Config) {
	v := reflect.ValueOf(cfg).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		section := t.Field(i)
		secVal := v.Field(i)
		if secVal.Kind() != reflect.Struct {
			continue
		}
		applyEnvStruct("RAPIDGO_"+strings.ToUpper(yamlName(section)), secVal)
	}
}

func applyEnvStruct(prefix string, v reflect.Value) {
	t := v.Type()
	for j := 0; j < v.NumField(); j++ {
		f := v.Field(j)
		if !f.CanSet() {
			continue
		}
		key := prefix + "_" + strings.ToUpper(yamlName(t.Field(j)))
		if f.Kind() == reflect.Struct {
			applyEnvStruct(key, f)
			continue
		}
		raw, ok := os.LookupEnv(key)
		if !ok {
			continue
		}
		_ = setFromString(f, raw)
	}
}

func yamlName(f reflect.StructField) string {
	tag := f.Tag.Get("yaml")
	if tag == "" {
		return strings.ToLower(f.Name)
	}
	return strings.Split(tag, ",")[0]
}

// setFromString 将字符串环境变量写入字段，支持 string/bool/int/duration/[]string。
func setFromString(f reflect.Value, raw string) error {
	switch f.Kind() {
	case reflect.String:
		f.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		f.SetBool(b)
	case reflect.Int, reflect.Int64:
		if f.Type() == reflect.TypeOf(time.Duration(0)) {
			d, err := time.ParseDuration(raw)
			if err != nil {
				// 兼容纯数字（按秒处理）
				n, nerr := strconv.ParseInt(raw, 10, 64)
				if nerr != nil {
					return err
				}
				d = time.Duration(n) * time.Second
			}
			f.SetInt(int64(d))
			return nil
		}
		n, err := strconv.ParseInt(raw, 10, f.Type().Bits())
		if err != nil {
			return err
		}
		f.SetInt(n)
	case reflect.Slice:
		if f.Type().Elem().Kind() == reflect.String {
			var vals []string
			for _, s := range strings.Split(raw, ",") {
				if s = strings.TrimSpace(s); s != "" {
					vals = append(vals, s)
				}
			}
			f.Set(reflect.ValueOf(vals))
		}
	default:
		return fmt.Errorf("config: unsupported env type %s", f.Kind())
	}
	return nil
}
