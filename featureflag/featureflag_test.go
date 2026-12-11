package featureflag

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustSet(t *testing.T, m *Manager, flags ...Flag) {
	t.Helper()
	for _, flag := range flags {
		if err := m.Set(flag); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEvaluatePrecedence(t *testing.T) {
	m := New()
	mustSet(t, m,
		Flag{Key: "off", Enabled: false, Percentage: 100, AllowUsers: []string{"alice"}},
		Flag{Key: "allow-user", Enabled: true, AllowUsers: []string{"alice"}},
		Flag{Key: "deny-user", Enabled: true, AllowUsers: []string{"alice"}, DenyUsers: []string{"alice"}},
		Flag{Key: "allow-tenant", Enabled: true, AllowTenants: []string{"t1"}},
		Flag{Key: "all", Enabled: true, Percentage: 100},
		Flag{Key: "none", Enabled: true, Percentage: 0},
		Flag{Key: "half", Enabled: true, Percentage: 50},
		Flag{Key: "tenant-bucket", Enabled: true, Percentage: 50, BucketBy: "tenant"},
	)
	alice := Target{UserID: "alice", TenantID: "t1"}
	cases := []struct {
		key     string
		target  Target
		enabled bool
		reason  string
	}{
		{"off", alice, false, ReasonDisabled},
		{"allow-user", alice, true, ReasonAllowed},
		{"allow-user", Target{UserID: "bob"}, false, ReasonOutOfBucket},
		{"deny-user", alice, false, ReasonDenied},
		{"allow-tenant", Target{UserID: "bob", TenantID: "t1"}, true, ReasonAllowed},
		{"allow-tenant", Target{UserID: "bob", TenantID: "t2"}, false, ReasonOutOfBucket},
		{"all", Target{}, true, ReasonPercentage},
		{"none", Target{UserID: "alice"}, false, ReasonOutOfBucket},
	}
	for _, tc := range cases {
		res, err := m.Evaluate(context.Background(), tc.key, tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		if res.Enabled != tc.enabled || res.Reason != tc.reason {
			t.Fatalf("%s %+v = %+v, want enabled=%v reason=%s", tc.key, tc.target, res, tc.enabled, tc.reason)
		}
	}

	// 50% 分桶对同一主体稳定，且结果与 bucket 值一致。
	for _, user := range []string{"u1", "u2", "u3", "u4", "u5"} {
		first, _ := m.Evaluate(context.Background(), "half", Target{UserID: user})
		second, _ := m.Evaluate(context.Background(), "half", Target{UserID: user})
		if first != second {
			t.Fatalf("unstable bucket for %s: %+v vs %+v", user, first, second)
		}
		if first.Bucket < 0 || (first.Bucket < 5000) != first.Enabled {
			t.Fatalf("bucket/enabled mismatch: %+v", first)
		}
	}

	// 未定义开关。
	if _, err := m.Evaluate(context.Background(), "missing", alice); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing error = %v", err)
	}
	if m.Enabled(context.Background(), "missing", alice) {
		t.Fatal("missing flag must be disabled")
	}
}

func TestPercentageDistribution(t *testing.T) {
	m := New()
	mustSet(t, m, Flag{Key: "rollout", Enabled: true, Percentage: 30})
	const total = 20000
	enabled := 0
	for i := 0; i < total; i++ {
		user := "user-" + strings.Repeat("x", 1) + string(rune('a'+i%26)) + "-" + itoa(i)
		if m.Enabled(context.Background(), "rollout", Target{UserID: user}) {
			enabled++
		}
	}
	ratio := float64(enabled) / total
	if ratio < 0.25 || ratio > 0.35 {
		t.Fatalf("30%% rollout enabled ratio = %.3f", ratio)
	}
}

func TestTenantBucketing(t *testing.T) {
	m := New()
	mustSet(t, m, Flag{Key: "tenant-rollout", Enabled: true, Percentage: 50, BucketBy: "tenant"})
	// 同一租户的不同用户必须得到相同结果。
	for i := 0; i < 50; i++ {
		tenant := "tenant-" + itoa(i)
		a := m.Enabled(context.Background(), "tenant-rollout", Target{UserID: "u1", TenantID: tenant})
		b := m.Enabled(context.Background(), "tenant-rollout", Target{UserID: "u2", TenantID: tenant})
		if a != b {
			t.Fatalf("tenant %s bucketed inconsistently", tenant)
		}
		if !a {
			res, _ := m.Evaluate(context.Background(), "tenant-rollout", Target{UserID: "u1", TenantID: tenant})
			if res.Reason != ReasonOutOfBucket {
				t.Fatalf("tenant result = %+v", res)
			}
		}
	}
	// 缺少分桶主体时不能误开。
	res, err := m.Evaluate(context.Background(), "tenant-rollout", Target{UserID: "u1"})
	if err != nil || res.Enabled || res.Reason != ReasonNoTarget {
		t.Fatalf("no tenant = %+v, %v", res, err)
	}
}

func TestContextTarget(t *testing.T) {
	m := New()
	mustSet(t, m, Flag{Key: "f", Enabled: true, AllowUsers: []string{"alice"}})
	ctx := WithTarget(context.Background(), Target{UserID: "alice"})
	if !m.EnabledFor(ctx, "f") {
		t.Fatal("EnabledFor should use context target")
	}
	if m.EnabledFor(context.Background(), "f") {
		t.Fatal("empty context target should be disabled")
	}
	if got := TargetFrom(ctx); got.UserID != "alice" {
		t.Fatalf("target = %+v", got)
	}
}

func TestReplaceAtomicAndValidation(t *testing.T) {
	m := New()
	mustSet(t, m, Flag{Key: "keep", Enabled: true, Percentage: 100})
	invalid := [][]Flag{
		{{Key: "a"}, {Key: "a"}},
		{{Key: ""}},
		{{Key: "a", Percentage: 101}},
		{{Key: "a", Percentage: -1}},
		{{Key: "a", BucketBy: "region"}},
	}
	for _, flags := range invalid {
		if err := m.Replace(flags); err == nil {
			t.Fatalf("flags %+v should fail", flags)
		}
		if !m.Enabled(context.Background(), "keep", Target{}) {
			t.Fatal("failed replace must not change existing flags")
		}
	}
	if err := m.Replace([]Flag{{Key: "new", Enabled: true, Percentage: 100}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get("keep"); ok {
		t.Fatal("successful replace should remove old flags")
	}
	if !m.Enabled(context.Background(), "new", Target{}) {
		t.Fatal("new flag missing")
	}
}

func TestSetDeleteListAndNormalize(t *testing.T) {
	m := New()
	if err := m.Set(Flag{
		Key:        "  f  ",
		Enabled:    true,
		AllowUsers: []string{" alice ", "alice", "", "bob"},
	}); err != nil {
		t.Fatal(err)
	}
	flag, ok := m.Get("f")
	if !ok {
		t.Fatal("flag missing")
	}
	if flag.BucketBy != "user" || len(flag.AllowUsers) != 2 {
		t.Fatalf("normalized flag = %+v", flag)
	}
	flag.AllowUsers[0] = "changed"
	if got, _ := m.Get("f"); got.AllowUsers[0] != "alice" {
		t.Fatal("Get must return a copy")
	}
	mustSet(t, m, Flag{Key: "a", Enabled: true}, Flag{Key: "b", Enabled: true})
	list := m.List()
	if len(list) != 3 || list[0].Key != "a" || list[1].Key != "b" || list[2].Key != "f" {
		t.Fatalf("list = %+v", list)
	}
	if !m.Delete("f") || m.Delete("f") {
		t.Fatal("delete semantics")
	}
}

func TestLoadYAMLAndJSON(t *testing.T) {
	m := New()
	yamlData := []byte(`
flags:
  - key: yaml-flag
    enabled: true
    percentage: 100
  - key: listed
    enabled: true
    allow_users: ["alice"]
`)
	if err := m.LoadYAML(yamlData); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled(context.Background(), "yaml-flag", Target{}) {
		t.Fatal("yaml flag missing")
	}
	if !m.Enabled(context.Background(), "listed", Target{UserID: "alice"}) {
		t.Fatal("yaml allow list missing")
	}

	bare := []byte("- key: bare\n  enabled: true\n  percentage: 100\n")
	if err := m.LoadYAML(bare); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get("bare"); !ok {
		t.Fatal("bare yaml list not loaded")
	}

	jsonData := []byte(`{"flags":[{"key":"json-flag","enabled":true,"percentage":100}]}`)
	if err := m.LoadJSON(jsonData); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled(context.Background(), "json-flag", Target{}) {
		t.Fatal("json flag missing")
	}
	if err := m.LoadJSON([]byte(`[{"key":"json-bare","enabled":true,"percentage":100}]`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get("json-bare"); !ok {
		t.Fatal("bare json list not loaded")
	}
	if err := m.LoadYAML([]byte("flags: []")); err != nil {
		t.Fatal(err)
	}
	if len(m.List()) != 0 {
		t.Fatal("empty flags file should clear flags")
	}

	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "flags.json")
	if err := os.WriteFile(jsonPath, jsonData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadFile(jsonPath); err != nil {
		t.Fatal(err)
	}
	yamlPath := filepath.Join(dir, "flags.yaml")
	if err := os.WriteFile(yamlPath, yamlData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadFile(yamlPath); err != nil {
		t.Fatal(err)
	}

	before := m.List()
	if err := m.LoadYAML([]byte("flags: [\n")); err == nil {
		t.Fatal("invalid yaml should fail")
	}
	after := m.List()
	if len(before) != len(after) {
		t.Fatal("failed load must not change flags")
	}
}

func TestFileSourceHotReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flags.yaml")
	writeFile := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("flags:\n  - key: hot\n    enabled: true\n    percentage: 100\n")

	m := New()
	source, err := NewFileSource(m, path, 5*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	source.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := source.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Stop(context.Background()) }()
	if !m.Enabled(context.Background(), "hot", Target{}) {
		t.Fatal("initial load missing")
	}

	// 关闭开关 -> 热更新生效。
	writeFile("flags:\n  - key: hot\n    enabled: false\n    percentage: 100\n")
	eventually(t, time.Second, func() bool { return !m.Enabled(context.Background(), "hot", Target{}) })

	// 非法文件 -> 保留旧配置。
	writeFile("flags: [\n")
	time.Sleep(30 * time.Millisecond)
	if m.Enabled(context.Background(), "hot", Target{}) {
		t.Fatal("invalid reload should keep previous flags")
	}
	writeFile("flags:\n  - key: hot\n    enabled: true\n    percentage: 100\n")
	eventually(t, time.Second, func() bool { return m.Enabled(context.Background(), "hot", Target{}) })

	if err := source.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := source.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestFileSourceErrors(t *testing.T) {
	if _, err := NewFileSource(nil, "x", 0); err == nil {
		t.Fatal("nil manager should fail")
	}
	if _, err := NewFileSource(New(), "", 0); err == nil {
		t.Fatal("empty path should fail")
	}
	path := filepath.Join(t.TempDir(), "missing.yaml")
	source, err := NewFileSource(New(), path, 5*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Start(context.Background()); err == nil {
		t.Fatal("missing file should fail start")
	}
	if err := source.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("flags: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	source, _ = NewFileSource(New(), bad, 5*time.Millisecond)
	if err := source.Start(context.Background()); err == nil {
		t.Fatal("invalid file should fail start")
	}
}

func TestStartTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flags.yaml")
	if err := os.WriteFile(path, []byte("flags:\n  - key: f\n    enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	source, _ := NewFileSource(New(), path, time.Hour)
	if err := source.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer source.Stop(context.Background())
	if err := source.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
}

func TestConcurrentEvaluateAndReplace(t *testing.T) {
	m := New()
	mustSet(t, m, Flag{Key: "f", Enabled: true, Percentage: 50})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				_, _ = m.Evaluate(context.Background(), "f", Target{UserID: itoa(i*1000 + j)})
				_ = m.List()
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = m.Replace([]Flag{{Key: "f", Enabled: true, Percentage: j % 101}})
			}
		}()
	}
	wg.Wait()
}

func eventually(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [12]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
