package httpx

import (
	"fmt"
	"mime/multipart"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
)

// BindQuery 将 URL 查询参数绑定到结构体（标签 form，缺省用字段名小写），
// 支持 string/bool/int/int64/float64/time.Duration/[]string。绑
// 定后执行 validate 校验。
func (c *Ctx) BindQuery(v any) error {
	return bindValues(v, c.R.URL.Query(), "query")
}

func bindValues(v any, values url.Values, source string) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Struct {
		return errorsx.New(errorsx.CodeValidation, "binding requires struct pointer")
	}
	elem := rv.Elem()
	t := elem.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := elem.Field(i)
		if !fv.CanSet() {
			continue
		}
		key := f.Tag.Get("form")
		if key == "" {
			key = strings.ToLower(f.Name)
		}
		rawValues, ok := values[key]
		if !ok || len(rawValues) == 0 {
			continue
		}
		if err := setFieldFromStrings(fv, rawValues); err != nil {
			return errorsx.Wrap(err, errorsx.CodeValidation,
				fmt.Sprintf("invalid %s param %s", source, key))
		}
	}
	if err := getValidator().Struct(v); err != nil {
		return validationError(err)
	}
	return nil
}

func setFieldFromStrings(fv reflect.Value, rawValues []string) error {
	if fv.Kind() != reflect.Slice {
		return setFieldFromString(fv, rawValues[0])
	}
	if fv.Type().Elem().Kind() != reflect.String {
		return fmt.Errorf("unsupported slice type %s", fv.Type())
	}
	var values []string
	for _, raw := range rawValues {
		for _, value := range strings.Split(raw, ",") {
			if value = strings.TrimSpace(value); value != "" {
				values = append(values, value)
			}
		}
	}
	fv.Set(reflect.ValueOf(values))
	return nil
}

func setFieldFromString(fv reflect.Value, raw string) error {
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int64:
		if fv.Type() == reflect.TypeOf(time.Duration(0)) {
			d, err := time.ParseDuration(raw)
			if err != nil {
				return err
			}
			fv.SetInt(int64(d))
			return nil
		}
		n, err := strconv.ParseInt(raw, 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Float64, reflect.Float32:
		f, err := strconv.ParseFloat(raw, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetFloat(f)
	default:
		return fmt.Errorf("unsupported type %s", fv.Kind())
	}
	return nil
}

// ---- 文件上传 ----

// FormFile 读取 multipart 上传文件字段。
func (c *Ctx) FormFile(name string) (multipart.File, *multipart.FileHeader, error) {
	f, h, err := c.R.FormFile(name)
	if err != nil {
		return nil, nil, errorsx.Wrap(err, errorsx.CodeBadRequest, "form file %s required")
	}
	return f, h, nil
}

// SaveUpload 读取上传文件字段并安全保存到 dir，单文件上限 maxBytes。
// 保留原有 API；需要 MIME/扩展名白名单时使用 SaveUploadWithOptions。
func (c *Ctx) SaveUpload(name, dir string, maxBytes int64) (savedName, originalName string, err error) {
	result, err := c.SaveUploadWithOptions(name, dir, UploadOptions{MaxBytes: maxBytes})
	return result.SavedName, result.OriginalName, err
}
