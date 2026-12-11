// Package search 提供与后端无关的搜索抽象和内存倒排索引实现，
// 支持中英文分词、BM25 相关性排序、字段过滤、排序与分页。
package search

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
)

var (
	// ErrInvalidDocument 表示文档 ID/字段非法。
	ErrInvalidDocument = errors.New("search: invalid document")
	// ErrInvalidQuery 表示查询参数非法。
	ErrInvalidQuery = errors.New("search: invalid query")
)

// Document 是一条可搜索文档。Fields 中字符串/字符串切片参与全文索引，
// 其余类型可用于过滤和排序。
type Document struct {
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields,omitempty"`
}

// FilterOp 是过滤操作符。
type FilterOp string

const (
	FilterEQ     FilterOp = "eq"
	FilterNE     FilterOp = "ne"
	FilterIn     FilterOp = "in"
	FilterGT     FilterOp = "gt"
	FilterGTE    FilterOp = "gte"
	FilterLT     FilterOp = "lt"
	FilterLTE    FilterOp = "lte"
	FilterPrefix FilterOp = "prefix"
	FilterExists FilterOp = "exists"
)

// Filter 是单个字段过滤条件。
type Filter struct {
	Field string   `json:"field"`
	Op    FilterOp `json:"op"`
	Value any      `json:"value,omitempty"`
}

// SortField 是排序字段。
type SortField struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// Query 是一次搜索请求。
type Query struct {
	Text     string      `json:"text,omitempty"`
	Fields   []string    `json:"fields,omitempty"` // 为空表示全部字段
	Filters  []Filter    `json:"filters,omitempty"`
	Sort     []SortField `json:"sort,omitempty"`
	Operator string      `json:"operator,omitempty"` // and（默认）/or
	Page     int         `json:"page,omitempty"`
	Size     int         `json:"size,omitempty"`
}

// Hit 是单条命中。
type Hit struct {
	ID     string         `json:"id"`
	Score  float64        `json:"score"`
	Fields map[string]any `json:"fields,omitempty"`
}

// Result 是搜索结果。
type Result struct {
	Hits  []Hit         `json:"hits"`
	Total int           `json:"total"`
	Page  int           `json:"page"`
	Size  int           `json:"size"`
	Took  time.Duration `json:"took"`
}

// Index 是搜索后端抽象，内存实现为 MemoryIndex；外部引擎可实现同一接口。
type Index interface {
	Upsert(ctx context.Context, docs ...Document) error
	Delete(ctx context.Context, ids ...string) error
	Search(ctx context.Context, query Query) (Result, error)
	Len() int
}

func normalizeQuery(q Query) (Query, error) {
	switch strings.ToLower(strings.TrimSpace(q.Operator)) {
	case "", "and":
		q.Operator = "and"
	case "or":
		q.Operator = "or"
	default:
		return Query{}, fmt.Errorf("%w: operator must be and or or", ErrInvalidQuery)
	}
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.Size <= 0 {
		q.Size = 20
	}
	if q.Size > 200 {
		q.Size = 200
	}
	seen := map[string]bool{}
	fields := make([]string, 0, len(q.Fields))
	for _, field := range q.Fields {
		field = strings.TrimSpace(field)
		if field == "" || seen[field] {
			continue
		}
		seen[field] = true
		fields = append(fields, field)
	}
	q.Fields = fields
	for i := range q.Filters {
		q.Filters[i].Field = strings.TrimSpace(q.Filters[i].Field)
		if q.Filters[i].Field == "" {
			return Query{}, fmt.Errorf("%w: filter field required", ErrInvalidQuery)
		}
		switch q.Filters[i].Op {
		case FilterEQ, FilterNE, FilterIn, FilterGT, FilterGTE, FilterLT, FilterLTE, FilterPrefix, FilterExists:
		default:
			return Query{}, fmt.Errorf("%w: unknown filter op %q", ErrInvalidQuery, q.Filters[i].Op)
		}
		if q.Filters[i].Op == FilterIn && !isSlice(q.Filters[i].Value) {
			return Query{}, fmt.Errorf("%w: in filter requires a slice value", ErrInvalidQuery)
		}
	}
	for i := range q.Sort {
		q.Sort[i].Field = strings.TrimSpace(q.Sort[i].Field)
		if q.Sort[i].Field == "" {
			return Query{}, fmt.Errorf("%w: sort field required", ErrInvalidQuery)
		}
	}
	return q, nil
}

func validateDocument(doc Document) error {
	doc.ID = strings.TrimSpace(doc.ID)
	if doc.ID == "" || len(doc.ID) > 256 {
		return fmt.Errorf("%w: id must be 1-256 bytes", ErrInvalidDocument)
	}
	for field := range doc.Fields {
		if strings.TrimSpace(field) == "" {
			return fmt.Errorf("%w: empty field name", ErrInvalidDocument)
		}
	}
	return nil
}

// tokenize 把文本切成小写词元；CJK 连续片段同时产生单字和二元组。
func tokenize(text string) []string {
	if text == "" {
		return nil
	}
	var tokens []string
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		for i, r := range cjk {
			tokens = append(tokens, string(r))
			if i+1 < len(cjk) {
				tokens = append(tokens, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func textParts(value any) []string {
	switch v := value.(type) {
	case string:
		if v != "" {
			return []string{v}
		}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func isSlice(value any) bool {
	if value == nil {
		return false
	}
	kind := reflect.TypeOf(value).Kind()
	return kind == reflect.Slice || kind == reflect.Array
}

func anyEqual(a, b any) bool {
	if af, ok := toFloat(a); ok {
		if bf, ok := toFloat(b); ok {
			return af == bf
		}
	}
	if at, ok := a.(time.Time); ok {
		if bt, ok := b.(time.Time); ok {
			return at.Equal(bt)
		}
	}
	return reflect.DeepEqual(a, b)
}

func toFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func compareValues(a, b any) int {
	if af, ok := toFloat(a); ok {
		if bf, ok := toFloat(b); ok {
			switch {
			case af < bf:
				return -1
			case af > bf:
				return 1
			default:
				return 0
			}
		}
	}
	if as, ok := a.(string); ok {
		if bs, ok := b.(string); ok {
			return strings.Compare(as, bs)
		}
	}
	if at, ok := a.(time.Time); ok {
		if bt, ok := b.(time.Time); ok {
			switch {
			case at.Before(bt):
				return -1
			case at.After(bt):
				return 1
			default:
				return 0
			}
		}
	}
	if ab, ok := a.(bool); ok {
		if bb, ok := b.(bool); ok {
			switch {
			case ab == bb:
				return 0
			case !ab:
				return -1
			default:
				return 1
			}
		}
	}
	return 0
}

func cloneFields(fields map[string]any) map[string]any {
	if fields == nil {
		return nil
	}
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	return out
}
