// Package i18n 提供 YAML 文案包、语言回退、Accept-Language 协商和请求级翻译。
package i18n

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/rapidgo/rapidgo/internal/yaml"
)

// Catalog 是 locale -> message key -> 文案。
type Catalog map[string]map[string]string

// Bundle 是不可变文案包，可并发使用。
type Bundle struct {
	defaultLocale string
	catalog       Catalog
	supported     []string
}

// New 创建文案包，defaultLocale 必须有对应 catalog。
func New(defaultLocale string, catalog Catalog) (*Bundle, error) {
	defaultLocale = normalizeLocale(defaultLocale)
	if defaultLocale == "" {
		return nil, fmt.Errorf("i18n: default locale required")
	}
	copied := make(Catalog, len(catalog))
	for locale, messages := range catalog {
		normalized := normalizeLocale(locale)
		if normalized == "" || len(messages) == 0 {
			return nil, fmt.Errorf("i18n: invalid catalog %q", locale)
		}
		if _, exists := copied[normalized]; exists {
			return nil, fmt.Errorf("i18n: duplicate locale %s", normalized)
		}
		copied[normalized] = make(map[string]string, len(messages))
		for key, message := range messages {
			if key == "" {
				return nil, fmt.Errorf("i18n: empty message key in %s", locale)
			}
			copied[normalized][key] = message
		}
	}
	if _, ok := copied[defaultLocale]; !ok {
		return nil, fmt.Errorf("i18n: default locale %s catalog missing", defaultLocale)
	}
	bundle := &Bundle{defaultLocale: defaultLocale, catalog: copied}
	for locale := range copied {
		bundle.supported = append(bundle.supported, locale)
	}
	sort.Strings(bundle.supported)
	return bundle, nil
}

// LoadFS 加载目录下 en.yaml、zh-CN.yaml 等文案文件。
func LoadFS(fsys fs.FS, directory string, defaultLocale string) (*Bundle, error) {
	entries, err := fs.ReadDir(fsys, directory)
	if err != nil {
		return nil, fmt.Errorf("i18n: read catalog directory: %w", err)
	}
	catalog := Catalog{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if extension != ".yaml" && extension != ".yml" {
			continue
		}
		data, err := fs.ReadFile(fsys, filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("i18n: read %s: %w", entry.Name(), err)
		}
		messages := map[string]string{}
		if err := yaml.Unmarshal(data, &messages); err != nil {
			return nil, fmt.Errorf("i18n: parse %s: %w", entry.Name(), err)
		}
		locale := strings.TrimSuffix(entry.Name(), extension)
		catalog[locale] = messages
	}
	return New(defaultLocale, catalog)
}

// T 按 locale 翻译 key，未命中时回退默认语言，最后返回 key 本身。args 使用 fmt.Sprintf。
func (b *Bundle) T(locale, key string, args ...any) string {
	if matched, ok := b.matchLocale(locale); ok {
		if message, exists := b.catalog[matched][key]; exists {
			return format(message, args)
		}
	}
	if message, ok := b.catalog[b.defaultLocale][key]; ok {
		return format(message, args)
	}
	return key
}

// Match 解析 Accept-Language，按 q 权重选择支持语言，无法匹配时返回默认语言。
func (b *Bundle) Match(header string) string {
	type preference struct {
		locale string
		q      float64
		order  int
	}
	preferences := []preference{}
	for i, item := range strings.Split(header, ",") {
		parts := strings.Split(strings.TrimSpace(item), ";")
		locale := strings.TrimSpace(parts[0])
		if locale == "" {
			continue
		}
		quality := 1.0
		for _, parameter := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
			if ok && strings.EqualFold(key, "q") {
				parsed, err := strconv.ParseFloat(value, 64)
				if err != nil {
					quality = 0
				} else {
					quality = parsed
				}
			}
		}
		if quality > 0 {
			preferences = append(preferences, preference{locale: locale, q: quality, order: i})
		}
	}
	sort.SliceStable(preferences, func(i, j int) bool { return preferences[i].q > preferences[j].q })
	for _, preference := range preferences {
		if preference.locale == "*" {
			return b.defaultLocale
		}
		if matched, ok := b.matchLocale(preference.locale); ok {
			return matched
		}
	}
	return b.defaultLocale
}

// DefaultLocale 返回默认语言。
func (b *Bundle) DefaultLocale() string { return b.defaultLocale }

func (b *Bundle) matchLocale(locale string) (string, bool) {
	locale = normalizeLocale(locale)
	if _, ok := b.catalog[locale]; ok {
		return locale, true
	}
	base := strings.SplitN(locale, "-", 2)[0]
	if _, ok := b.catalog[base]; ok {
		return base, true
	}
	for _, supported := range b.supported {
		if strings.HasPrefix(supported, base+"-") {
			return supported, true
		}
	}
	return "", false
}

func normalizeLocale(locale string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-"))
}

func format(message string, args []any) string {
	if len(args) == 0 {
		return message
	}
	return fmt.Sprintf(message, args...)
}

type localeContextKey struct{}

// WithLocale 将协商后的语言写入请求 Context。
func WithLocale(ctx context.Context, locale string) context.Context {
	return context.WithValue(ctx, localeContextKey{}, normalizeLocale(locale))
}

// LocaleFrom 读取请求语言。
func LocaleFrom(ctx context.Context) string {
	locale, _ := ctx.Value(localeContextKey{}).(string)
	return locale
}

// T 使用请求 Context 中的 Bundle 和 Locale 翻译；未安装 Bundle 时返回 key。
func T(ctx context.Context, key string, args ...any) string {
	bundle, _ := ctx.Value(bundleContextKey{}).(*Bundle)
	if bundle == nil {
		return key
	}
	return bundle.T(LocaleFrom(ctx), key, args...)
}

type bundleContextKey struct{}

// WithBundle 将文案包和协商语言写入请求 Context，供 T 使用。
func WithBundle(ctx context.Context, bundle *Bundle, locale string) context.Context {
	return WithLocale(context.WithValue(ctx, bundleContextKey{}, bundle), locale)
}
