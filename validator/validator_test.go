package validator

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type address struct {
	City string `validate:"required"`
}
type request struct {
	Name     string   `validate:"required,min=2,max=8"`
	Email    string   `validate:"omitempty,email"`
	Homepage string   `validate:"omitempty,url"`
	Age      int      `validate:"gte=0,lte=150"`
	Role     string   `validate:"required,oneof=admin user guest"`
	Tags     []string `validate:"max=3,dive,required"`
	Address  address
	When     time.Time
}

func TestStructValidation(t *testing.T) {
	v := New(WithRequiredStructEnabled())
	valid := request{Name: "alice", Email: "a@example.com", Homepage: "https://example.com",
		Age: 30, Role: "admin", Tags: []string{"a"}, Address: address{City: "Shanghai"}, When: time.Now()}
	if err := v.Struct(&valid); err != nil {
		t.Fatalf("valid = %v", err)
	}
	invalid := request{Name: "a", Email: "bad", Homepage: "not-url", Age: 200, Role: "root", Tags: []string{"ok", ""}, Address: address{}}
	err := v.Struct(invalid)
	var errs ValidationErrors
	if !errors.As(err, &errs) || len(errs) < 6 {
		t.Fatalf("invalid = %v", err)
	}
	fields := map[string]bool{}
	for _, field := range errs {
		fields[field.Field()] = true
		if field.Tag() == "" || field.Error() == "" {
			t.Fatalf("field error = %#v", field)
		}
	}
	for _, want := range []string{"Name", "Email", "Homepage", "Age", "Role", "Tags[1]", "Address.City"} {
		if !fields[want] {
			t.Fatalf("missing field %s in %v", want, fields)
		}
	}
	if err := v.Struct(nil); err == nil {
		t.Fatal("nil should fail")
	}
	var nilPtr *request
	if err := v.Struct(nilPtr); err == nil {
		t.Fatal("nil pointer should fail")
	}
}

func TestOmitEmptyAndOptional(t *testing.T) {
	v := New()
	type optional struct {
		Email string `validate:"omitempty,email"`
		Age   int    `validate:"omitempty,gte=18"`
	}
	if err := v.Struct(optional{}); err != nil {
		t.Fatalf("empty optional = %v", err)
	}
	if err := v.Struct(optional{Email: "bad"}); err == nil {
		t.Fatal("bad email should fail")
	}
	if err := v.Struct(optional{Age: 17}); err == nil {
		t.Fatal("age should fail")
	}
}

func TestCustomAndDive(t *testing.T) {
	v := New()
	if err := v.RegisterValidation("rg", func(fl FieldLevel) bool {
		return strings.HasPrefix(fl.Field().String(), "RG-") && fl.Param() == "prefix"
	}); err != nil {
		t.Fatal(err)
	}
	if err := v.RegisterValidation("rg", func(FieldLevel) bool { return true }); err == nil {
		t.Fatal("duplicate should fail")
	}
	if err := v.RegisterValidation("", nil); err == nil {
		t.Fatal("empty should fail")
	}
	type custom struct {
		Code string   `validate:"rg=prefix"`
		Tags []string `validate:"dive,rg"` // param empty => custom false
	}
	if err := v.Struct(custom{Code: "RG-1", Tags: []string{"RG-1"}}); err == nil {
		t.Fatal("dive custom without param should fail")
	}
	type good struct {
		Code string `validate:"rg=prefix"`
	}
	if err := v.Struct(good{Code: "RG-1"}); err != nil {
		t.Fatalf("custom = %v", err)
	}
}

func TestOtherRules(t *testing.T) {
	v := New()
	type rules struct {
		Alpha  string `validate:"alpha"`
		Alnum  string `validate:"alphanum"`
		UUID   string `validate:"uuid"`
		IP     string `validate:"ip"`
		IPv4   string `validate:"ipv4"`
		IPv6   string `validate:"ipv6"`
		Str    string `validate:"contains=bc,startswith=a,endswith=c"`
		Number string `validate:"numeric"`
		Eq     int    `validate:"eq=3"`
		Ne     int    `validate:"ne=3"`
		Len    string `validate:"len=3"`
	}
	value := rules{Alpha: "abc", Alnum: "a1", UUID: "550e8400-e29b-41d4-a716-446655440000",
		IP: "127.0.0.1", IPv4: "1.2.3.4", IPv6: "::1", Str: "abc", Number: "3.14", Eq: 3, Ne: 4, Len: "abc"}
	if err := v.Struct(value); err != nil {
		t.Fatalf("rules = %v", err)
	}
	value.Alpha = "a1"
	value.UUID = "bad"
	value.IP = "bad"
	value.IPv4 = "::1"
	value.IPv6 = "1.2.3.4"
	value.Number = "x"
	value.Eq = 4
	value.Ne = 3
	value.Len = "ab"
	if err := v.Struct(value); err == nil {
		t.Fatal("invalid rules should fail")
	}
}
