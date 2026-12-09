package orm

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
)

const cursorPrefix = "v1."

// CursorPage 是基于数值主键倒序的游标分页结果。
type CursorPage[T any] struct {
	List       []T    `json:"list"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// ListCursor 使用 id < cursor 向前翻页，避免深 OFFSET。T 必须包含无符号整数 ID 字段；
// size 默认 20、上限 100，cursor 为空时从第一页开始。调用方应在翻页间保持相同过滤条件。
func (r *Repo[T]) ListCursor(ctx context.Context, cursor string, size int, conds ...ListCondition) (CursorPage[T], error) {
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	q := r.db.WithContext(ctx).Model(new(T))
	for _, cond := range conds {
		q = cond(q)
	}
	if cursor != "" {
		id, err := decodeCursor(cursor)
		if err != nil {
			return CursorPage[T]{}, err
		}
		q = q.Where("id < ?", id)
	}
	list := make([]T, 0, size+1)
	if err := q.Order("id DESC").Limit(size + 1).Find(&list).Error; err != nil {
		return CursorPage[T]{}, errorsx.Wrap(err, errorsx.CodeDB, "cursor list failed")
	}
	result := CursorPage[T]{List: list}
	if len(list) <= size {
		return result, nil
	}
	result.List = list[:size]
	result.HasMore = true
	lastID, err := unsignedModelID(list[size-1])
	if err != nil {
		return CursorPage[T]{}, errorsx.Wrap(err, errorsx.CodeInternal, "encode cursor failed")
	}
	result.NextCursor = encodeCursor(lastID)
	return result, nil
}

func encodeCursor(id uint64) string {
	return cursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatUint(id, 10)))
}

func decodeCursor(cursor string) (uint64, error) {
	if !strings.HasPrefix(cursor, cursorPrefix) {
		return 0, errorsx.New(errorsx.CodeValidation, "invalid cursor")
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cursor, cursorPrefix))
	if err != nil {
		return 0, errorsx.New(errorsx.CodeValidation, "invalid cursor")
	}
	id, err := strconv.ParseUint(string(data), 10, 64)
	if err != nil || id == 0 {
		return 0, errorsx.New(errorsx.CodeValidation, "invalid cursor")
	}
	return id, nil
}

func unsignedModelID(model any) (uint64, error) {
	value := reflect.ValueOf(model)
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return 0, fmt.Errorf("nil model")
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return 0, fmt.Errorf("model must be struct, got %s", value.Kind())
	}
	id := value.FieldByName("ID")
	if !id.IsValid() {
		return 0, fmt.Errorf("model ID field not found")
	}
	switch id.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return id.Uint(), nil
	default:
		return 0, fmt.Errorf("model ID must be unsigned integer, got %s", id.Kind())
	}
}
