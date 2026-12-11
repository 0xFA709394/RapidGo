// Package featureflag 提供轻量特性开关：全局开关、用户/租户白名单与黑名单、
// 按用户或租户稳定分流的百分比灰度，以及 YAML/JSON 文件热加载。
package featureflag

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/rapidgo/rapidgo/internal/yaml"
)

// 评估原因，便于日志、指标与排查。
const (
	ReasonNotFound    = "not_found"
	ReasonDisabled    = "disabled"
	ReasonDenied      = "denied"
	ReasonAllowed     = "allowed"
	ReasonPercentage  = "percentage"
	ReasonOutOfBucket = "out_of_bucket"
	ReasonNoTarget    = "no_target"
)

// ErrNotFound 表示开关未定义。
var ErrNotFound = errors.New("featureflag: flag not found")

// Flag 是一个特性开关定义。
type Flag struct {
	Key          string   `json:"key" yaml:"key"`
	Description  string   `json:"description,omitempty" yaml:"description,omitempty"`
	Enabled      bool     `json:"enabled" yaml:"enabled"`
	Percentage   int      `json:"percentage,omitempty" yaml:"percentage,omitempty"`
	BucketBy     string   `json:"bucket_by,omitempty" yaml:"bucket_by,omitempty"` // user（默认）或 tenant
	AllowUsers   []string `json:"allow_users,omitempty" yaml:"allow_users,omitempty"`
	DenyUsers    []string `json:"deny_users,omitempty" yaml:"deny_users,omitempty"`
	AllowTenants []string `json:"allow_tenants,omitempty" yaml:"allow_tenants,omitempty"`
	DenyTenants  []string `json:"deny_tenants,omitempty" yaml:"deny_tenants,omitempty"`
}

// Target 是评估主体。
type Target struct {
	UserID   string
	TenantID string
}

// Result 是一次评估结果。
type Result struct {
	Key     string
	Enabled bool
	Reason  string
	Bucket  int // 0-9999；未进入分桶时为 -1
}

// Manager 并发安全的特性开关管理器。
type Manager struct {
	mu    sync.RWMutex
	flags map[string]Flag
}

// New 创建空管理器。
func New() *Manager { return &Manager{flags: map[string]Flag{}} }

// Set 新增或覆盖单个开关。
func (m *Manager) Set(flag Flag) error {
	normalized, err := normalizeFlag(flag)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.flags[normalized.Key] = normalized
	m.mu.Unlock()
	return nil
}

// Replace 原子替换全部开关；任一非法定义都会失败且不修改现有配置。
func (m *Manager) Replace(flags []Flag) error {
	next := make(map[string]Flag, len(flags))
	for _, flag := range flags {
		normalized, err := normalizeFlag(flag)
		if err != nil {
			return err
		}
		if _, exists := next[normalized.Key]; exists {
			return fmt.Errorf("featureflag: duplicate flag %q", normalized.Key)
		}
		next[normalized.Key] = normalized
	}
	m.mu.Lock()
	m.flags = next
	m.mu.Unlock()
	return nil
}

// Delete 删除开关，返回是否存在。
func (m *Manager) Delete(key string) bool {
	key = strings.TrimSpace(key)
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.flags[key]
	delete(m.flags, key)
	return ok
}

// Get 返回开关副本。
func (m *Manager) Get(key string) (Flag, bool) {
	key = strings.TrimSpace(key)
	m.mu.RLock()
	defer m.mu.RUnlock()
	flag, ok := m.flags[key]
	return cloneFlag(flag), ok
}

// List 返回按 key 排序的全部开关副本。
func (m *Manager) List() []Flag {
	m.mu.RLock()
	flags := make([]Flag, 0, len(m.flags))
	for _, flag := range m.flags {
		flags = append(flags, cloneFlag(flag))
	}
	m.mu.RUnlock()
	sort.Slice(flags, func(i, j int) bool { return flags[i].Key < flags[j].Key })
	return flags
}

// Evaluate 评估开关。未定义返回 ErrNotFound；ctx 取消时返回 ctx 错误。
func (m *Manager) Evaluate(ctx context.Context, key string, target Target) (Result, error) {
	key = strings.TrimSpace(key)
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	m.mu.RLock()
	flag, ok := m.flags[key]
	m.mu.RUnlock()
	if !ok {
		return Result{Key: key, Reason: ReasonNotFound, Bucket: -1}, ErrNotFound
	}
	result := Result{Key: key, Bucket: -1}
	if !flag.Enabled {
		result.Reason = ReasonDisabled
		return result, nil
	}
	userID := strings.TrimSpace(target.UserID)
	tenantID := strings.TrimSpace(target.TenantID)
	if contains(flag.DenyUsers, userID) || contains(flag.DenyTenants, tenantID) {
		result.Reason = ReasonDenied
		return result, nil
	}
	if contains(flag.AllowUsers, userID) || contains(flag.AllowTenants, tenantID) {
		result.Enabled = true
		result.Reason = ReasonAllowed
		return result, nil
	}
	if flag.Percentage >= 100 {
		result.Enabled = true
		result.Reason = ReasonPercentage
		return result, nil
	}
	if flag.Percentage <= 0 {
		result.Reason = ReasonOutOfBucket
		return result, nil
	}
	identifier := ""
	if flag.BucketBy == "tenant" {
		identifier = tenantID
	} else {
		identifier = userID
	}
	if identifier == "" {
		result.Reason = ReasonNoTarget
		return result, nil
	}
	bucket := bucketOf(flag.Key, identifier)
	result.Bucket = bucket
	if bucket < flag.Percentage*100 {
		result.Enabled = true
		result.Reason = ReasonPercentage
	} else {
		result.Reason = ReasonOutOfBucket
	}
	return result, nil
}

// Enabled 返回开关是否启用；未定义或出错时返回 false。
func (m *Manager) Enabled(ctx context.Context, key string, target Target) bool {
	result, err := m.Evaluate(ctx, key, target)
	return err == nil && result.Enabled
}

// EnabledFor 从 ctx 读取 Target 后评估，便于在请求链路中传递用户/租户。
func (m *Manager) EnabledFor(ctx context.Context, key string) bool {
	return m.Enabled(ctx, key, TargetFrom(ctx))
}

// LoadYAML 从 YAML 加载开关，支持 `flags:` 包装或裸数组。
func (m *Manager) LoadYAML(data []byte) error {
	flags, err := decodeFlags(data, true)
	if err != nil {
		return err
	}
	return m.Replace(flags)
}

// LoadJSON 从 JSON 加载开关，支持 {"flags":[...]} 或裸数组。
func (m *Manager) LoadJSON(data []byte) error {
	flags, err := decodeFlags(data, false)
	if err != nil {
		return err
	}
	return m.Replace(flags)
}

// LoadFile 按扩展名加载 .json 或 .yaml/.yml 文件。
func (m *Manager) LoadFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("featureflag: stat %s: %w", path, err)
	}
	if info.Size() > maxConfigBytes {
		return fmt.Errorf("featureflag: %s exceeds %d bytes", path, maxConfigBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("featureflag: read %s: %w", path, err)
	}
	if strings.EqualFold(path[strings.LastIndex(path, ".")+1:], "json") {
		return m.LoadJSON(data)
	}
	return m.LoadYAML(data)
}

const maxConfigBytes = 8 << 20

func decodeFlags(data []byte, yamlInput bool) ([]Flag, error) {
	var doc any
	if yamlInput {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("featureflag: parse yaml: %w", err)
		}
	} else {
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("featureflag: parse json: %w", err)
		}
	}
	switch doc.(type) {
	case []any:
		var list []Flag
		var err error
		if yamlInput {
			err = yaml.Unmarshal(data, &list)
		} else {
			err = json.Unmarshal(data, &list)
		}
		if err != nil {
			return nil, fmt.Errorf("featureflag: parse flags array: %w", err)
		}
		return list, nil
	case map[string]any:
		var wrapper struct {
			Flags []Flag `json:"flags" yaml:"flags"`
		}
		var err error
		if yamlInput {
			err = yaml.Unmarshal(data, &wrapper)
		} else {
			err = json.Unmarshal(data, &wrapper)
		}
		if err != nil {
			return nil, fmt.Errorf("featureflag: parse flags object: %w", err)
		}
		if wrapper.Flags == nil {
			return []Flag{}, nil
		}
		return wrapper.Flags, nil
	default:
		return nil, fmt.Errorf("featureflag: expected flags array or {flags: [...]}")
	}
}

func normalizeFlag(flag Flag) (Flag, error) {
	flag.Key = strings.TrimSpace(flag.Key)
	if flag.Key == "" {
		return Flag{}, fmt.Errorf("featureflag: flag key required")
	}
	if len(flag.Key) > 128 {
		return Flag{}, fmt.Errorf("featureflag: flag key %q exceeds 128 bytes", flag.Key)
	}
	for _, r := range flag.Key {
		if r <= ' ' || r == 0x7F {
			return Flag{}, fmt.Errorf("featureflag: flag key %q contains whitespace/control characters", flag.Key)
		}
	}
	if flag.Percentage < 0 || flag.Percentage > 100 {
		return Flag{}, fmt.Errorf("featureflag: flag %q percentage must be 0-100", flag.Key)
	}
	if flag.BucketBy == "" {
		flag.BucketBy = "user"
	}
	switch flag.BucketBy {
	case "user", "tenant":
	default:
		return Flag{}, fmt.Errorf("featureflag: flag %q bucket_by must be user or tenant", flag.Key)
	}
	flag.AllowUsers = normalizeIDs(flag.AllowUsers)
	flag.DenyUsers = normalizeIDs(flag.DenyUsers)
	flag.AllowTenants = normalizeIDs(flag.AllowTenants)
	flag.DenyTenants = normalizeIDs(flag.DenyTenants)
	return flag, nil
}

func normalizeIDs(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneFlag(flag Flag) Flag {
	flag.AllowUsers = append([]string(nil), flag.AllowUsers...)
	flag.DenyUsers = append([]string(nil), flag.DenyUsers...)
	flag.AllowTenants = append([]string(nil), flag.AllowTenants...)
	flag.DenyTenants = append([]string(nil), flag.DenyTenants...)
	return flag
}

func contains(values []string, target string) bool {
	if target == "" {
		return false
	}
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// bucketOf 返回 0-9999 的稳定分桶值；flag key 与主体共同参与哈希。
func bucketOf(flagKey, identifier string) int {
	sum := sha256.Sum256([]byte(flagKey + "\x00" + identifier))
	return int(binary.BigEndian.Uint64(sum[:8]) % 10000)
}

type targetKey struct{}

// WithTarget 把评估主体写入 context。
func WithTarget(ctx context.Context, target Target) context.Context {
	return context.WithValue(ctx, targetKey{}, target)
}

// TargetFrom 从 context 读取评估主体；不存在返回零值。
func TargetFrom(ctx context.Context) Target {
	if ctx == nil {
		return Target{}
	}
	target, _ := ctx.Value(targetKey{}).(Target)
	return target
}
