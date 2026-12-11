// Package validator 是框架内置的结构体标签校验器，兼容常用 go-playground/validator
// 的 Struct/FieldLevel/ValidationErrors API，覆盖 required、min/max、gte/lte、oneof、
// email、url、dive 等常用规则及自定义标签。
package validator

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// FieldLevel 是自定义校验函数可访问的字段上下文。
type FieldLevel interface {
	Field() reflect.Value
	Param() string
	FieldName() string
	Parent() reflect.Value
	Top() reflect.Value
}

// Func 是自定义校验函数。
type Func func(FieldLevel) bool

// Option 配置 Validate。
type Option func(*Validate)

// WithRequiredStructEnabled 兼容 go-playground 的选项；本实现始终校验嵌套结构体。
func WithRequiredStructEnabled() Option { return func(*Validate) {} }

// Validate 是可复用（并发安全）的校验器。
type Validate struct {
	mu      sync.RWMutex
	custom  map[string]Func
	options []Option
}

// New 创建校验器。
func New(opts ...Option) *Validate {
	v := &Validate{custom: map[string]Func{}, options: opts}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	return v
}

// RegisterValidation 注册自定义标签；重复标签返回错误。
func (v *Validate) RegisterValidation(tag string, fn Func) error {
	tag = strings.TrimSpace(tag)
	if tag == "" || fn == nil {
		return errors.New("validator: tag and function required")
	}
	if strings.ContainsAny(tag, ",= ") {
		return fmt.Errorf("validator: invalid tag %q", tag)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, exists := v.custom[tag]; exists {
		return fmt.Errorf("validator: tag %s already registered", tag)
	}
	v.custom[tag] = fn
	return nil
}

// FieldError 描述一个字段校验错误。
type FieldError struct {
	field string
	tag   string
	param string
	value any
	kind  reflect.Kind
	typ   reflect.Type
}

func (e FieldError) Field() string      { return e.field }
func (e FieldError) Tag() string        { return e.tag }
func (e FieldError) Param() string      { return e.param }
func (e FieldError) Value() any         { return e.value }
func (e FieldError) Kind() reflect.Kind { return e.kind }
func (e FieldError) Type() reflect.Type { return e.typ }
func (e FieldError) Error() string {
	if e.param != "" {
		return fmt.Sprintf("field %s failed %s=%s", e.field, e.tag, e.param)
	}
	return fmt.Sprintf("field %s failed %s", e.field, e.tag)
}

// ValidationErrors 是字段错误集合。
type ValidationErrors []FieldError

func (e ValidationErrors) Error() string {
	parts := make([]string, 0, len(e))
	for _, field := range e {
		parts = append(parts, field.Error())
	}
	return strings.Join(parts, "; ")
}

// Struct 校验结构体/指针。
func (v *Validate) Struct(value any) error {
	if value == nil {
		return errors.New("validator: nil value")
	}
	rv := reflect.ValueOf(value)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return errors.New("validator: nil pointer")
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return errors.New("validator: struct required")
	}
	var errs ValidationErrors
	v.validateStruct(rv, rv, "", &errs, 0)
	if len(errs) > 0 {
		return errs
	}
	return nil
}

func (v *Validate) validateStruct(value reflect.Value, top reflect.Value, prefix string, errs *ValidationErrors, depth int) {
	if depth > 32 {
		return
	}
	typ := value.Type()
	for i := 0; i < value.NumField(); i++ {
		fieldType := typ.Field(i)
		if fieldType.PkgPath != "" {
			continue // unexported
		}
		field := value.Field(i)
		if !field.CanInterface() {
			continue
		}
		name := fieldType.Name
		if prefix != "" {
			name = prefix + "." + name
		}
		tag := fieldType.Tag.Get("validate")
		if tag == "-" {
			continue
		}
		v.validateField(field, fieldType, tag, name, value, top, errs, depth)
	}
}

func (v *Validate) validateField(field reflect.Value, fieldType reflect.StructField, tag, name string, parent, top reflect.Value, errs *ValidationErrors, depth int) {
	rules := splitRules(tag)
	if len(rules) == 0 {
		v.validateNested(field, name, parent, top, errs, depth)
		return
	}
	skipRemaining := false
	for index, rule := range rules {
		if rule == "" {
			continue
		}
		if rule == "omitempty" {
			if isZero(field) {
				return
			}
			continue
		}
		if rule == "dive" {
			v.validateDive(field, rules[index+1:], name, parent, top, errs, depth)
			return
		}
		if skipRemaining {
			break
		}
		ruleName, param := rule, ""
		if cut := strings.IndexByte(rule, '='); cut >= 0 {
			ruleName, param = rule[:cut], rule[cut+1:]
		}
		if ok := v.applyRule(field, ruleName, param, name, parent, top); !ok {
			*errs = append(*errs, FieldError{field: name, tag: ruleName, param: param,
				value: safeInterface(field), kind: field.Kind(), typ: field.Type()})
			skipRemaining = true
		}
	}
	if !skipRemaining {
		v.validateNested(field, name, parent, top, errs, depth)
	}
}

func (v *Validate) validateNested(field reflect.Value, name string, parent, top reflect.Value, errs *ValidationErrors, depth int) {
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return
		}
		field = field.Elem()
	}
	if field.Kind() != reflect.Struct {
		return
	}
	if field.Type() == reflect.TypeOf(timeType) {
		return
	}
	v.validateStruct(field, top, name, errs, depth+1)
}

func (v *Validate) validateDive(field reflect.Value, rules []string, name string, parent, top reflect.Value, errs *ValidationErrors, depth int) {
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return
		}
		field = field.Elem()
	}
	switch field.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < field.Len(); i++ {
			itemName := fmt.Sprintf("%s[%d]", name, i)
			v.validateValue(field.Index(i), rules, itemName, parent, top, errs, depth)
		}
	case reflect.Map:
		for _, key := range field.MapKeys() {
			itemName := fmt.Sprintf("%s[%v]", name, key.Interface())
			v.validateValue(field.MapIndex(key), rules, itemName, parent, top, errs, depth)
		}
	default:
		*errs = append(*errs, FieldError{field: name, tag: "dive", param: "", value: safeInterface(field)})
	}
}

func (v *Validate) validateValue(field reflect.Value, rules []string, name string, parent, top reflect.Value, errs *ValidationErrors, depth int) {
	for _, rule := range rules {
		if rule == "" || rule == "omitempty" && isZero(field) {
			return
		}
		ruleName, param := rule, ""
		if cut := strings.IndexByte(rule, '='); cut >= 0 {
			ruleName, param = rule[:cut], rule[cut+1:]
		}
		if !v.applyRule(field, ruleName, param, name, parent, top) {
			*errs = append(*errs, FieldError{field: name, tag: ruleName, param: param,
				value: safeInterface(field), kind: field.Kind(), typ: field.Type()})
			return
		}
	}
	v.validateNested(field, name, parent, top, errs, depth)
}

func (v *Validate) applyRule(field reflect.Value, rule, param, name string, parent, top reflect.Value) bool {
	v.mu.RLock()
	custom := v.custom[rule]
	v.mu.RUnlock()
	if custom != nil {
		return custom(fieldLevel{field: field, name: name, parent: parent, top: top, param: param})
	}
	switch rule {
	case "required":
		return !isZero(field)
	case "min":
		n, err := strconv.ParseFloat(param, 64)
		return err == nil && compareLength(field) >= n
	case "max":
		n, err := strconv.ParseFloat(param, 64)
		return err == nil && compareLength(field) <= n
	case "len":
		n, err := strconv.ParseFloat(param, 64)
		return err == nil && compareLength(field) == n
	case "eq":
		return compareValue(field, param, func(a, b float64) bool { return a == b })
	case "ne":
		return compareValue(field, param, func(a, b float64) bool { return a != b })
	case "gt":
		return compareValue(field, param, func(a, b float64) bool { return a > b })
	case "gte":
		return compareValue(field, param, func(a, b float64) bool { return a >= b })
	case "lt":
		return compareValue(field, param, func(a, b float64) bool { return a < b })
	case "lte":
		return compareValue(field, param, func(a, b float64) bool { return a <= b })
	case "oneof":
		value := stringValue(field)
		for _, allowed := range strings.Fields(param) {
			if value == allowed {
				return true
			}
		}
		return false
	case "email":
		value := stringValue(field)
		address, err := mail.ParseAddress(value)
		return err == nil && address.Address == value && strings.Contains(value, "@")
	case "url":
		parsed, err := url.ParseRequestURI(stringValue(field))
		return err == nil && parsed.Scheme != "" && parsed.Host != ""
	case "uuid":
		return uuidPattern.MatchString(stringValue(field))
	case "numeric":
		value := stringValue(field)
		if value == "" {
			return false
		}
		_, err := strconv.ParseFloat(value, 64)
		return err == nil
	case "alpha":
		return allRunes(field, func(r rune) bool { return unicode.IsLetter(r) })
	case "alphanum":
		return allRunes(field, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
	case "contains":
		return strings.Contains(stringValue(field), param)
	case "startswith":
		return strings.HasPrefix(stringValue(field), param)
	case "endswith":
		return strings.HasSuffix(stringValue(field), param)
	case "ip":
		return net.ParseIP(stringValue(field)) != nil
	case "ipv4":
		ip := net.ParseIP(stringValue(field))
		return ip != nil && ip.To4() != nil
	case "ipv6":
		ip := net.ParseIP(stringValue(field))
		return ip != nil && ip.To4() == nil
	default:
		return false
	}
}

func compareLength(field reflect.Value) float64 {
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return 0
		}
		field = field.Elem()
	}
	switch field.Kind() {
	case reflect.String, reflect.Array, reflect.Slice, reflect.Map:
		return float64(field.Len())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(field.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(field.Uint())
	case reflect.Float32, reflect.Float64:
		return field.Float()
	default:
		return 0
	}
}

func compareValue(field reflect.Value, param string, cmp func(a, b float64) bool) bool {
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return false
		}
		field = field.Elem()
	}
	expected, err := strconv.ParseFloat(param, 64)
	if err != nil {
		return false
	}
	switch field.Kind() {
	case reflect.String:
		return cmp(float64(len(field.String())), expected)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return cmp(float64(field.Int()), expected)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return cmp(float64(field.Uint()), expected)
	case reflect.Float32, reflect.Float64:
		return cmp(field.Float(), expected)
	default:
		return false
	}
}

func stringValue(field reflect.Value) string {
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return ""
		}
		field = field.Elem()
	}
	if field.Kind() != reflect.String {
		return ""
	}
	return field.String()
}

func allRunes(field reflect.Value, fn func(rune) bool) bool {
	value := stringValue(field)
	if value == "" {
		return false
	}
	for _, r := range value {
		if !fn(r) {
			return false
		}
	}
	return true
}

func isZero(value reflect.Value) bool {
	if !value.IsValid() {
		return true
	}
	if value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface {
		return value.IsNil()
	}
	return value.IsZero()
}

func safeInterface(value reflect.Value) any {
	if value.IsValid() && value.CanInterface() {
		return value.Interface()
	}
	return nil
}

func splitRules(tag string) []string {
	if strings.TrimSpace(tag) == "" {
		return nil
	}
	return strings.Split(tag, ",")
}

type fieldLevel struct {
	field  reflect.Value
	name   string
	parent reflect.Value
	top    reflect.Value
	param  string
}

func (f fieldLevel) Field() reflect.Value  { return f.field }
func (f fieldLevel) Param() string         { return f.param }
func (f fieldLevel) FieldName() string     { return f.name }
func (f fieldLevel) Parent() reflect.Value { return f.parent }
func (f fieldLevel) Top() reflect.Value    { return f.top }

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

var timeType = reflect.TypeOf(time.Time{})
