package httpx

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/rapidgo/rapidgo/errorsx"
)

// BindQuery 将 URL 查询参数绑定到结构体（标签 form，缺省用字段名小写），
// 支持 string/bool/int/int64/float64/time.Duration/[]string。绑
// 定后执行 validate 校验。
func (c *Ctx) BindQuery(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Struct {
		return errorsx.New(errorsx.CodeValidation, "BindQuery requires struct pointer")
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
		raw := c.R.URL.Query().Get(key)
		if raw == "" {
			continue
		}
		if err := setFieldFromString(fv, raw); err != nil {
			return errorsx.Wrap(err, errorsx.CodeValidation,
				fmt.Sprintf("invalid query param %s", key))
		}
	}
	if err := getValidator().Struct(v); err != nil {
		return validationError(err)
	}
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
	case reflect.Slice:
		if fv.Type().Elem().Kind() == reflect.String {
			var vals []string
			for _, s := range strings.Split(raw, ",") {
				if s = strings.TrimSpace(s); s != "" {
					vals = append(vals, s)
				}
			}
			fv.Set(reflect.ValueOf(vals))
		}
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

// SaveUpload 读取上传文件字段并保存到 dir（文件名加随机前缀防覆盖/穿越），
// 单文件上限 maxBytes；返回保存的绝对文件名与原始文件名。
func (c *Ctx) SaveUpload(name, dir string, maxBytes int64) (savedName, originalName string, err error) {
	if maxBytes <= 0 {
		maxBytes = 32 << 20 // 32MB
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, maxBytes+1<<20) // 余量给表单其他字段
	f, h, err := c.FormFile(name)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	if h.Size > maxBytes {
		return "", "", errorsx.New(errorsx.CodeValidation, "file too large")
	}
	originalName = filepath.Base(h.Filename)
	ext := filepath.Ext(originalName)
	// 清洗扩展名（仅保留字母数字点）
	ext = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' {
			return r
		}
		return -1
	}, ext)
	savedName = uuid.NewString() + ext
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", errorsx.Wrap(err, errorsx.CodeInternal, "mkdir failed")
	}
	out, err := os.Create(filepath.Join(dir, savedName))
	if err != nil {
		return "", "", errorsx.Wrap(err, errorsx.CodeInternal, "create file failed")
	}
	defer out.Close()
	if _, err := io.Copy(out, f); err != nil {
		return "", "", errorsx.Wrap(err, errorsx.CodeInternal, "write file failed")
	}
	return savedName, originalName, nil
}
