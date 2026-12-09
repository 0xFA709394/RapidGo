package i18n_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/rapidgo/rapidgo/i18n"
)

func testBundle(t *testing.T) *i18n.Bundle {
	t.Helper()
	fsys := fstest.MapFS{
		"locales/en.yaml":    {Data: []byte("hello: Hello, %s!\ngoodbye: Goodbye\n")},
		"locales/zh-CN.yaml": {Data: []byte("hello: 你好，%s！\n")},
		"locales/zh.yaml":    {Data: []byte("hello: 你好，%s！\ngoodbye: 再见\n")},
	}
	bundle, err := i18n.LoadFS(fsys, "locales", "en")
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestLoadFSAndTranslate(t *testing.T) {
	bundle := testBundle(t)
	if got := bundle.T("zh-CN", "hello", "世界"); got != "你好，世界！" {
		t.Fatalf("translation = %q", got)
	}
	if got := bundle.T("zh-TW", "goodbye"); got != "再见" {
		t.Fatalf("base language translation = %q", got)
	}
	if got := bundle.T("zh-CN", "goodbye"); got != "Goodbye" {
		t.Fatalf("default fallback = %q", got)
	}
	if got := bundle.T("fr", "unknown"); got != "unknown" {
		t.Fatalf("unknown key = %q", got)
	}
}

func TestAcceptLanguage(t *testing.T) {
	bundle := testBundle(t)
	tests := map[string]string{
		"fr, zh-CN;q=0.8, en;q=0.9":  "en",
		"fr, zh-CN;q=0.95, en;q=0.9": "zh-cn",
		"zh-TW":                      "zh",
		"fr":                         "en",
		"en;q=invalid, zh;q=0.8":     "zh",
		"*":                          "en",
	}
	for header, expected := range tests {
		if got := bundle.Match(header); got != expected {
			t.Fatalf("Match(%q) = %q, want %q", header, got, expected)
		}
	}
}

func TestContextTranslation(t *testing.T) {
	bundle := testBundle(t)
	ctx := i18n.WithBundle(context.Background(), bundle, "zh-CN")
	if i18n.LocaleFrom(ctx) != "zh-cn" {
		t.Fatalf("locale = %q", i18n.LocaleFrom(ctx))
	}
	if got := i18n.T(ctx, "hello", "世界"); got != "你好，世界！" {
		t.Fatalf("context translation = %q", got)
	}
	if got := i18n.T(context.Background(), "hello"); got != "hello" {
		t.Fatalf("missing bundle translation = %q", got)
	}
}

func TestBundleValidation(t *testing.T) {
	if _, err := i18n.New("en", i18n.Catalog{}); err == nil {
		t.Fatal("expected missing default catalog error")
	}
	if _, err := i18n.New("en", i18n.Catalog{"en": {"hello": "hello"}, "EN": {"hello": "duplicate"}}); err == nil {
		t.Fatal("expected duplicate locale error")
	}
	if _, err := i18n.LoadFS(fstest.MapFS{"locales/en.yaml": {Data: []byte("bad: [yaml")}}, "locales", "en"); err == nil {
		t.Fatal("expected YAML error")
	}
}
