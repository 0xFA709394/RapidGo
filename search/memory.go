package search

import (
	"context"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

type docEntry struct {
	id       string
	fields   map[string]any
	tokens   map[string]map[string]int // field -> token -> tf
	lengths  map[string]int            // field -> token count
	postings map[string]map[string]int // token -> field -> tf
}

// MemoryIndex 是进程内倒排索引，适合中小数据集、测试与本地搜索；
// 大数据量或多实例场景建议实现 Index 接口接入专用搜索服务。
type MemoryIndex struct {
	mu          sync.RWMutex
	docs        map[string]*docEntry
	postings    map[string]map[string]map[string]int // token -> docID -> field -> tf
	fieldTotals map[string]int
}

var _ Index = (*MemoryIndex)(nil)

// NewMemory 创建空内存索引。
func NewMemory() *MemoryIndex {
	return &MemoryIndex{
		docs:        map[string]*docEntry{},
		postings:    map[string]map[string]map[string]int{},
		fieldTotals: map[string]int{},
	}
}

// Len 返回文档数。
func (m *MemoryIndex) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.docs)
}

// Upsert 批量写入/覆盖文档，整批在同一把锁内完成。
func (m *MemoryIndex) Upsert(ctx context.Context, docs ...Document) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	entries := make([]*docEntry, 0, len(docs))
	for _, doc := range docs {
		doc.ID = strings.TrimSpace(doc.ID)
		if err := validateDocument(doc); err != nil {
			return err
		}
		entries = append(entries, buildEntry(doc))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range entries {
		if old, ok := m.docs[entry.id]; ok {
			m.removeEntryLocked(old)
		}
		m.docs[entry.id] = entry
		for field, count := range entry.lengths {
			m.fieldTotals[field] += count
		}
		for token, fieldTFs := range entry.postings {
			byDoc := m.postings[token]
			if byDoc == nil {
				byDoc = map[string]map[string]int{}
				m.postings[token] = byDoc
			}
			byDoc[entry.id] = fieldTFs
		}
	}
	return nil
}

// Delete 批量删除文档；不存在的 ID 忽略。
func (m *MemoryIndex) Delete(ctx context.Context, ids ...string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if entry, ok := m.docs[id]; ok {
			m.removeEntryLocked(entry)
		}
	}
	return nil
}

// Clear 清空索引。
func (m *MemoryIndex) Clear() {
	m.mu.Lock()
	m.docs = map[string]*docEntry{}
	m.postings = map[string]map[string]map[string]int{}
	m.fieldTotals = map[string]int{}
	m.mu.Unlock()
}

func buildEntry(doc Document) *docEntry {
	entry := &docEntry{
		id:       doc.ID,
		fields:   cloneFields(doc.Fields),
		tokens:   map[string]map[string]int{},
		lengths:  map[string]int{},
		postings: map[string]map[string]int{},
	}
	for field, value := range doc.Fields {
		parts := textParts(value)
		if len(parts) == 0 {
			continue
		}
		tokens := tokenize(strings.Join(parts, " "))
		if len(tokens) == 0 {
			continue
		}
		counts := make(map[string]int, len(tokens))
		for _, token := range tokens {
			counts[token]++
		}
		entry.tokens[field] = counts
		entry.lengths[field] = len(tokens)
		for token, tf := range counts {
			terms := entry.postings[token]
			if terms == nil {
				terms = map[string]int{}
				entry.postings[token] = terms
			}
			terms[field] = tf
		}
	}
	return entry
}

func (m *MemoryIndex) removeEntryLocked(entry *docEntry) {
	for field, count := range entry.lengths {
		m.fieldTotals[field] -= count
	}
	for token := range entry.postings {
		byDoc := m.postings[token]
		if byDoc == nil {
			continue
		}
		delete(byDoc, entry.id)
		if len(byDoc) == 0 {
			delete(m.postings, token)
		}
	}
	delete(m.docs, entry.id)
}

// Search 执行搜索。默认 AND 语义，按 BM25 分数降序；也可按字段排序。
func (m *MemoryIndex) Search(ctx context.Context, query Query) (Result, error) {
	start := time.Now()
	q, err := normalizeQuery(query)
	if err != nil {
		return Result{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	terms := uniqueTokens(tokenize(q.Text))

	m.mu.RLock()
	defer m.mu.RUnlock()
	n := len(m.docs)
	fields := make(map[string]bool, len(q.Fields))
	for _, field := range q.Fields {
		fields[field] = true
	}
	selected := func(field string) bool { return len(fields) == 0 || fields[field] }

	candidates := m.candidates(terms, q.Operator, selected)
	hits := make([]Hit, 0, len(candidates))
	avgdl := m.averageLength(fields, n)
	for id := range candidates {
		if ctx != nil && len(hits)%256 == 0 {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}
		entry := m.docs[id]
		if entry == nil || !matchesFilters(entry.fields, q.Filters) {
			continue
		}
		score := 0.0
		if len(terms) > 0 {
			score = m.bm25(entry, terms, fields, n, avgdl)
		}
		hits = append(hits, Hit{ID: entry.id, Score: score, Fields: cloneFields(entry.fields)})
	}

	sortHits(hits, q.Sort)
	total := len(hits)
	startIndex := (q.Page - 1) * q.Size
	if startIndex > total {
		startIndex = total
	}
	endIndex := startIndex + q.Size
	if endIndex > total {
		endIndex = total
	}
	return Result{
		Hits:  hits[startIndex:endIndex],
		Total: total,
		Page:  q.Page,
		Size:  q.Size,
		Took:  time.Since(start),
	}, nil
}

func uniqueTokens(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tokens))
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if token == "" || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

func (m *MemoryIndex) candidates(terms []string, operator string, selected func(string) bool) map[string]bool {
	if len(terms) == 0 {
		out := make(map[string]bool, len(m.docs))
		for id := range m.docs {
			out[id] = true
		}
		return out
	}
	var out map[string]bool
	for i, term := range terms {
		posting := m.postings[term]
		termDocs := make(map[string]bool, len(posting))
		for id, fieldTFs := range posting {
			for field := range fieldTFs {
				if selected(field) {
					termDocs[id] = true
					break
				}
			}
		}
		if i == 0 {
			out = termDocs
			continue
		}
		if operator == "or" {
			for id := range termDocs {
				out[id] = true
			}
			continue
		}
		for id := range out {
			if !termDocs[id] {
				delete(out, id)
			}
		}
		if len(out) == 0 {
			return out
		}
	}
	return out
}

func (m *MemoryIndex) averageLength(fields map[string]bool, n int) float64 {
	if n == 0 {
		return 1
	}
	total := 0
	for field, length := range m.fieldTotals {
		if len(fields) == 0 || fields[field] {
			total += length
		}
	}
	if total == 0 {
		return 1
	}
	return float64(total) / float64(n)
}

func (m *MemoryIndex) bm25(entry *docEntry, terms []string, fields map[string]bool, n int, avgdl float64) float64 {
	docLength := 0
	for field, length := range entry.lengths {
		if len(fields) == 0 || fields[field] {
			docLength += length
		}
	}
	score := 0.0
	for _, term := range terms {
		fieldTFs := entry.postings[term]
		tf := 0
		for field, count := range fieldTFs {
			if len(fields) == 0 || fields[field] {
				tf += count
			}
		}
		if tf == 0 {
			continue
		}
		df := len(m.postings[term])
		idf := math.Log(1 + (float64(n-df)+0.5)/(float64(df)+0.5))
		denom := float64(tf) + bm25K1*(1-bm25B+bm25B*float64(docLength)/avgdl)
		score += idf * float64(tf) * (bm25K1 + 1) / denom
	}
	return score
}

func matchesFilters(fields map[string]any, filters []Filter) bool {
	for _, filter := range filters {
		value, ok := fields[filter.Field]
		exists := ok && value != nil
		if filter.Op == FilterExists {
			want, ok := filter.Value.(bool)
			if !ok {
				want = true
			}
			if exists != want {
				return false
			}
			continue
		}
		if !exists {
			return false
		}
		if !matchFilter(value, filter) {
			return false
		}
	}
	return true
}

func matchFilter(value any, filter Filter) bool {
	switch filter.Op {
	case FilterEQ:
		return anyEqual(value, filter.Value)
	case FilterNE:
		return !anyEqual(value, filter.Value)
	case FilterIn:
		for _, item := range toSlice(filter.Value) {
			if anyEqual(value, item) {
				return true
			}
		}
		return false
	case FilterPrefix:
		prefix, ok := filter.Value.(string)
		if !ok {
			return false
		}
		if s, ok := value.(string); ok {
			return strings.HasPrefix(s, prefix)
		}
		for _, s := range textParts(value) {
			if strings.HasPrefix(s, prefix) {
				return true
			}
		}
		return false
	case FilterGT, FilterGTE, FilterLT, FilterLTE:
		cmp := compareValues(value, filter.Value)
		switch filter.Op {
		case FilterGT:
			return cmp > 0
		case FilterGTE:
			return cmp >= 0
		case FilterLT:
			return cmp < 0
		case FilterLTE:
			return cmp <= 0
		}
	}
	return false
}

func toSlice(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []string:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out
	}
	kind := reflect.TypeOf(value)
	if kind == nil || (kind.Kind() != reflect.Slice && kind.Kind() != reflect.Array) {
		return nil
	}
	rv := reflect.ValueOf(value)
	out := make([]any, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		out[i] = rv.Index(i).Interface()
	}
	return out
}

func sortHits(hits []Hit, fields []SortField) {
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		for _, field := range fields {
			va, oka := a.Fields[field.Field]
			vb, okb := b.Fields[field.Field]
			if !oka && !okb {
				continue
			}
			if !oka {
				return false
			}
			if !okb {
				return true
			}
			cmp := compareValues(va, vb)
			if cmp != 0 {
				if field.Desc {
					return cmp > 0
				}
				return cmp < 0
			}
		}
		if len(fields) == 0 && a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.ID < b.ID
	})
}
