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

	"gopkg.in/yaml.v3"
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
}

type App struct {
	Name string `yaml:"name"` // 应用名，用于日志与进程标识
	Env  string `yaml:"env"`  // dev|test|prod
}

type HTTP struct {
	Enabled          bool          `yaml:"enabled"`
	Addr             string        `yaml:"addr"`
	ReadTimeout      time.Duration `yaml:"read_timeout"`
	WriteTimeout     time.Duration `yaml:"write_timeout"`
	IdleTimeout      time.Duration `yaml:"idle_timeout"`
	ShutdownTimeout  time.Duration `yaml:"shutdown_timeout"`
	StaticDir        string        `yaml:"static_dir"`         // 静态文件目录，空则不启用
	CORSAllowOrigins []string      `yaml:"cors_allow_origins"` // 空=允许所有
	AccessLog        bool          `yaml:"access_log"`
}

type GRPC struct {
	Enabled   bool   `yaml:"enabled"`
	Addr      string `yaml:"addr"`
	Reflect   bool   `yaml:"reflect"`    // 注册 gRPC reflection（调试用）
	AuthToken string `yaml:"auth_token"` // 非空则校验 metadata token
}

type Log struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"` // console|json
}

type DB struct {
	Enabled         bool          `yaml:"enabled"`
	Driver          string        `yaml:"driver"` // sqlite|mysql|postgres
	DSN             string        `yaml:"dsn"`
	MaxOpenConns    int           `yaml:"max_open_conns"`
	MaxIdleConns    int           `yaml:"max_idle_conns"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime"`
	AutoMigrate     bool          `yaml:"auto_migrate"` // App 启动时自动建表
}

type Redis struct {
	Enabled  bool   `yaml:"enabled"`
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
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
	Driver  string   `yaml:"driver"` // memory|kafka
	Brokers []string `yaml:"brokers"`
}

type IM struct {
	Enabled           bool   `yaml:"enabled"`
	Path              string `yaml:"path"`                 // WebSocket 端点，默认 /im/ws
	History           bool   `yaml:"history"`              // 消息是否落库
	MaxHistoryPerRoom int    `yaml:"max_history_per_room"` // 拉取离线消息单房间上限
}

// Default 返回内置默认配置：开箱即可运行（sqlite + memory MQ，HTTP 开、其余按需）。
func Default() *Config {
	return &Config{
		App: App{Name: "rapidgo-app", Env: "dev"},
		HTTP: HTTP{
			Enabled:         true,
			Addr:            ":8080",
			ReadTimeout:     15 * time.Second,
			WriteTimeout:    15 * time.Second,
			IdleTimeout:     60 * time.Second,
			ShutdownTimeout: 5 * time.Second,
			AccessLog:       true,
		},
		GRPC: GRPC{Enabled: false, Addr: ":9090", Reflect: true},
		Log:  Log{Level: "info", Format: "console"},
		DB: DB{
			Enabled:      true,
			Driver:       "sqlite",
			DSN:          "./data/app.db",
			MaxOpenConns: 20,
			MaxIdleConns: 5,
			AutoMigrate:  true,
		},
		Redis: Redis{Enabled: false, Addr: "127.0.0.1:6379"},
		Cron:  Cron{Enabled: false},
		JWT:   JWT{Secret: "", TTL: 24 * time.Hour, Issuer: "rapidgo"},
		MQ:    MQ{Driver: "memory"},
		IM:    IM{Enabled: false, Path: "/im/ws", History: true, MaxHistoryPerRoom: 200},
	}
}

// Load 读取配置文件（path 为空则只取默认值）并叠加环境变量。
func Load(path string) (*Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("config: parse %s: %w", path, err)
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
		secName := yamlName(section)
		secVal := v.Field(i)
		if secVal.Kind() != reflect.Struct {
			continue
		}
		for j := 0; j < secVal.NumField(); j++ {
			f := secVal.Field(j)
			if !f.CanSet() {
				continue
			}
			key := "RAPIDGO_" + strings.ToUpper(secName) + "_" + strings.ToUpper(yamlName(secVal.Type().Field(j)))
			raw, ok := os.LookupEnv(key)
			if !ok {
				continue
			}
			_ = setFromString(f, raw)
		}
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
