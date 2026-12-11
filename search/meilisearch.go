package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MeilisearchConfig 配置 Meilisearch 搜索后端。
type MeilisearchConfig struct {
	Host       string // 例如 http://localhost:7700
	APIKey     string
	Index      string // 索引 UID
	PrimaryKey string // 默认 id

	HTTPClient  *http.Client
	Timeout     time.Duration
	NoWait      bool          // true 时不等待异步任务完成
	WaitTimeout time.Duration // 默认 10s
}

// MeilisearchIndex 实现 search.Index，文档字段直接写入 Meilisearch。
// 需要预先在 Meilisearch 配置 filterable/sortable/searchable 属性（或使用其默认规则）。
type MeilisearchIndex struct {
	base        *url.URL
	apiKey      string
	index       string
	primaryKey  string
	client      *http.Client
	noWait      bool
	waitTimeout time.Duration

	mu      sync.Mutex
	lastLen int
}

var _ Index = (*MeilisearchIndex)(nil)

// MeilisearchError 是 Meilisearch 返回的 HTTP/任务错误。
type MeilisearchError struct {
	Status  int
	Code    string
	Message string
}

func (e *MeilisearchError) Error() string {
	if e == nil {
		return "search: meilisearch error"
	}
	return fmt.Sprintf("search: meilisearch %s (%d): %s", e.Code, e.Status, e.Message)
}

// NewMeilisearch 创建 Meilisearch 索引适配器。
func NewMeilisearch(cfg MeilisearchConfig) (*MeilisearchIndex, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("search: meilisearch host required")
	}
	base, err := url.Parse(host)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("search: invalid meilisearch host %q", host)
	}
	index := strings.TrimSpace(cfg.Index)
	if index == "" {
		return nil, errors.New("search: meilisearch index required")
	}
	primaryKey := strings.TrimSpace(cfg.PrimaryKey)
	if primaryKey == "" {
		primaryKey = "id"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.WaitTimeout <= 0 {
		cfg.WaitTimeout = 10 * time.Second
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &MeilisearchIndex{
		base: base, apiKey: cfg.APIKey, index: index, primaryKey: primaryKey,
		client: client, noWait: cfg.NoWait, waitTimeout: cfg.WaitTimeout,
	}, nil
}

// Upsert 写入/覆盖文档。
func (m *MeilisearchIndex) Upsert(ctx context.Context, docs ...Document) error {
	if len(docs) == 0 {
		return nil
	}
	payload := make([]map[string]any, 0, len(docs))
	for _, doc := range docs {
		if strings.TrimSpace(doc.ID) == "" {
			return fmt.Errorf("%w: id required", ErrInvalidDocument)
		}
		fields := make(map[string]any, len(doc.Fields)+1)
		for key, value := range doc.Fields {
			if key == "" {
				return fmt.Errorf("%w: empty field name", ErrInvalidDocument)
			}
			fields[key] = value
		}
		fields[m.primaryKey] = doc.ID
		payload = append(payload, fields)
	}
	query := url.Values{"primaryKey": []string{m.primaryKey}}
	var task taskResponse
	if err := m.do(ctx, http.MethodPost, m.indexPath()+"/documents", query, payload, &task); err != nil {
		return err
	}
	return m.wait(ctx, task)
}

// Delete 删除文档。
func (m *MeilisearchIndex) Delete(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("%w: id required", ErrInvalidDocument)
		}
	}
	var task taskResponse
	if err := m.do(ctx, http.MethodPost, m.indexPath()+"/documents/delete-batch", nil, ids, &task); err != nil {
		return err
	}
	return m.wait(ctx, task)
}

// Search 执行搜索与过滤。
func (m *MeilisearchIndex) Search(ctx context.Context, query Query) (Result, error) {
	normalized, err := normalizeQuery(query)
	if err != nil {
		return Result{}, err
	}
	filter, err := meiliFilter(normalized.Filters)
	if err != nil {
		return Result{}, err
	}
	body := map[string]any{
		"q":                normalized.Text,
		"offset":           (normalized.Page - 1) * normalized.Size,
		"limit":            normalized.Size,
		"showRankingScore": true,
	}
	if filter != "" {
		body["filter"] = filter
	}
	if len(normalized.Sort) > 0 {
		sort := make([]string, 0, len(normalized.Sort))
		for _, field := range normalized.Sort {
			dir := "asc"
			if field.Desc {
				dir = "desc"
			}
			sort = append(sort, field.Field+":"+dir)
		}
		body["sort"] = sort
	}
	if len(normalized.Fields) > 0 {
		body["attributesToSearchOn"] = normalized.Fields
	}
	var response struct {
		Hits               []map[string]any `json:"hits"`
		EstimatedTotalHits int              `json:"estimatedTotalHits"`
		TotalHits          int              `json:"totalHits"`
		ProcessingTimeMS   int64            `json:"processingTimeMs"`
	}
	started := time.Now()
	if err := m.do(ctx, http.MethodPost, m.indexPath()+"/search", nil, body, &response); err != nil {
		return Result{}, err
	}
	total := response.EstimatedTotalHits
	if total == 0 {
		total = response.TotalHits
	}
	result := Result{Hits: make([]Hit, 0, len(response.Hits)), Total: total,
		Page: normalized.Page, Size: normalized.Size, Took: time.Duration(response.ProcessingTimeMS) * time.Millisecond}
	if result.Took == 0 {
		result.Took = time.Since(started)
	}
	for _, raw := range response.Hits {
		hit := Hit{Fields: map[string]any{}}
		for key, value := range raw {
			switch key {
			case "_rankingScore":
				if score, ok := value.(float64); ok {
					hit.Score = score
				}
			case "_formatted", "_matchesPosition":
			default:
				hit.Fields[key] = value
			}
		}
		if id, ok := hit.Fields[m.primaryKey].(string); ok {
			hit.ID = id
		}
		result.Hits = append(result.Hits, hit)
	}
	return result, nil
}

// Len 返回索引文档数；失败时返回最近一次已知值。
func (m *MeilisearchIndex) Len() int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var stats struct {
		NumberOfDocuments int `json:"numberOfDocuments"`
	}
	if err := m.do(ctx, http.MethodGet, m.indexPath()+"/stats", nil, nil, &stats); err != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.lastLen
	}
	m.mu.Lock()
	m.lastLen = stats.NumberOfDocuments
	m.mu.Unlock()
	return stats.NumberOfDocuments
}

func (m *MeilisearchIndex) indexPath() string {
	return "/indexes/" + url.PathEscape(m.index)
}

func (m *MeilisearchIndex) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	target := *m.base
	target.Path = strings.TrimRight(m.base.Path, "/") + path
	if query != nil {
		target.RawQuery = query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("search: marshal meilisearch request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return fmt.Errorf("search: build meilisearch request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if m.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+m.apiKey)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("search: meilisearch request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("search: read meilisearch response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &apiErr)
		return &MeilisearchError{Status: resp.StatusCode, Code: apiErr.Code,
			Message: strings.TrimSpace(apiErr.Message)}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("search: decode meilisearch response: %w", err)
		}
	}
	return nil
}

type taskResponse struct {
	TaskUID int64  `json:"taskUid"`
	UID     int64  `json:"uid"`
	Status  string `json:"status"`
}

func (m *MeilisearchIndex) wait(ctx context.Context, task taskResponse) error {
	if m.noWait {
		return nil
	}
	uid := task.TaskUID
	if uid == 0 {
		uid = task.UID
	}
	if uid == 0 {
		return nil
	}
	if task.Status == "succeeded" {
		return nil
	}
	deadline := time.Now().Add(m.waitTimeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("search: meilisearch task %d timeout", uid)
		}
		var current struct {
			Status string `json:"status"`
			Error  *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := m.do(ctx, http.MethodGet, "/tasks/"+strconv.FormatInt(uid, 10), nil, nil, &current); err != nil {
			return err
		}
		switch current.Status {
		case "succeeded":
			return nil
		case "failed", "canceled":
			message := current.Status
			if current.Error != nil && current.Error.Message != "" {
				message = current.Error.Message
			}
			return &MeilisearchError{Code: "task_" + current.Status, Message: message}
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func meiliFilter(filters []Filter) (string, error) {
	parts := make([]string, 0, len(filters))
	for _, filter := range filters {
		field := strings.TrimSpace(filter.Field)
		if field == "" || strings.ContainsAny(field, " \t\r\n=<>!()[]\"'") {
			return "", fmt.Errorf("%w: invalid filter field %q", ErrInvalidQuery, filter.Field)
		}
		var part string
		switch filter.Op {
		case FilterEQ:
			part = field + " = " + meiliValue(filter.Value)
		case FilterNE:
			part = field + " != " + meiliValue(filter.Value)
		case FilterGT:
			part = field + " > " + meiliValue(filter.Value)
		case FilterGTE:
			part = field + " >= " + meiliValue(filter.Value)
		case FilterLT:
			part = field + " < " + meiliValue(filter.Value)
		case FilterLTE:
			part = field + " <= " + meiliValue(filter.Value)
		case FilterPrefix:
			value, ok := filter.Value.(string)
			if !ok {
				return "", fmt.Errorf("%w: prefix value must be string", ErrInvalidQuery)
			}
			part = field + " STARTS WITH " + meiliString(value)
		case FilterIn:
			values, ok := meiliSlice(filter.Value)
			if !ok {
				return "", fmt.Errorf("%w: in value must be array", ErrInvalidQuery)
			}
			items := make([]string, 0, len(values))
			for _, value := range values {
				items = append(items, meiliValue(value))
			}
			part = field + " IN [" + strings.Join(items, ", ") + "]"
		case FilterExists:
			part = field + " EXISTS"
		default:
			return "", fmt.Errorf("%w: unsupported filter operator %q", ErrInvalidQuery, filter.Op)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " AND "), nil
}

func meiliValue(value any) string {
	switch typed := value.(type) {
	case string:
		return meiliString(typed)
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int8:
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint:
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case nil:
		return "null"
	default:
		data, _ := json.Marshal(value)
		return string(data)
	}
}

func meiliSlice(value any) ([]any, bool) {
	if values, ok := value.([]any); ok {
		return values, true
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil, false
	}
	values := make([]any, 0, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		values = append(values, rv.Index(i).Interface())
	}
	return values, true
}

func meiliString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
