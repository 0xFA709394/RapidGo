package openapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
)

type schemaAddress struct {
	City string `json:"city" validate:"required"`
}

type schemaUser struct {
	ID        uuid.UUID         `json:"id" validate:"required"`
	Name      string            `json:"name" validate:"required,min=2,max=32" doc:"用户名称"`
	Age       int               `json:"age,omitempty" validate:"gte=0,lte=150"`
	Email     string            `json:"email" validate:"omitempty,email"`
	Homepage  string            `json:"homepage,omitempty" validate:"omitempty,url"`
	Role      string            `json:"role" validate:"required,oneof=admin user guest"`
	Address   *schemaAddress    `json:"address,omitempty"`
	Tags      []string          `json:"tags,omitempty" validate:"max=10"`
	Meta      map[string]string `json:"meta,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	Avatar    []byte            `json:"avatar,omitempty"`
	Ignored   string            `json:"-"`
	internal  string
}

type schemaNode struct {
	Name     string        `json:"name" validate:"required"`
	Children []*schemaNode `json:"children,omitempty"`
}

type schemaBase struct {
	ID string `json:"id"`
}

type schemaEmbedded struct {
	schemaBase
	Title string `json:"title"`
}

func TestSchemaOfStruct(t *testing.T) {
	r := NewRegistry()
	ref := r.SchemaOf(schemaUser{})
	if ref.Ref != "#/components/schemas/schemaUser" {
		t.Fatalf("ref = %q", ref.Ref)
	}
	schemas := r.Schemas()
	user := schemas["schemaUser"]
	if user == nil {
		t.Fatalf("missing component, got %v", schemas)
	}
	if user.Type != "object" {
		t.Fatalf("type = %q", user.Type)
	}
	props := user.Properties
	if len(props) != 11 {
		t.Fatalf("properties = %d: %v", len(props), keys(props))
	}
	if _, ok := props["Ignored"]; ok {
		t.Fatal("json:- field must be skipped")
	}
	if _, ok := props["internal"]; ok {
		t.Fatal("unexported field must be skipped")
	}
	if got := props["id"].Format; got != "uuid" {
		t.Fatalf("id format = %q", got)
	}
	if got := props["name"]; got.MinLength == nil || *got.MinLength != 2 || got.MaxLength == nil || *got.MaxLength != 32 {
		t.Fatalf("name bounds = %+v", got)
	}
	if props["name"].Description != "用户名称" {
		t.Fatalf("name description = %q", props["name"].Description)
	}
	if got := props["email"].Format; got != "email" {
		t.Fatalf("email format = %q", got)
	}
	if got := props["homepage"].Format; got != "uri" {
		t.Fatalf("homepage format = %q", got)
	}
	if got := props["age"]; got.Minimum == nil || *got.Minimum != 0 || got.Maximum == nil || *got.Maximum != 150 {
		t.Fatalf("age bounds = %+v", got)
	}
	if got := props["role"].Enum; !reflect.DeepEqual(got, []any{"admin", "user", "guest"}) {
		t.Fatalf("role enum = %#v", got)
	}
	if got := props["address"]; got.Ref != "#/components/schemas/schemaAddress" || got.Nullable {
		t.Fatalf("address = %+v", got)
	}
	if got := props["tags"]; got.Type != "array" || got.MaxItems == nil || *got.MaxItems != 10 {
		t.Fatalf("tags = %+v", got)
	}
	if got := props["meta"].AdditionalProperties; got == nil {
		t.Fatalf("meta additionalProperties missing: %+v", props["meta"])
	}
	if got := props["created_at"]; got.Type != "string" || got.Format != "date-time" {
		t.Fatalf("created_at = %+v", got)
	}
	if got := props["avatar"]; got.Type != "string" || got.Format != "byte" {
		t.Fatalf("avatar = %+v", got)
	}

	wantRequired := []string{"id", "name", "role"}
	if !reflect.DeepEqual(user.Required, wantRequired) {
		t.Fatalf("required = %v, want %v", user.Required, wantRequired)
	}
	if _, ok := schemas["schemaAddress"]; !ok {
		t.Fatal("nested struct component missing")
	}
}

func TestSchemaRecursiveType(t *testing.T) {
	r := NewRegistry()
	ref := r.SchemaOf(&schemaNode{})
	if ref.Ref != "#/components/schemas/schemaNode" {
		t.Fatalf("ref = %q", ref.Ref)
	}
	node := r.Schemas()["schemaNode"]
	children := node.Properties["children"]
	if children == nil || children.Type != "array" || children.Items == nil {
		t.Fatalf("children = %+v", children)
	}
	if children.Items.Ref != ref.Ref {
		t.Fatalf("recursive ref = %q, want %q", children.Items.Ref, ref.Ref)
	}
}

func TestSchemaPointerAndPrimitive(t *testing.T) {
	r := NewRegistry()
	s := r.SchemaOf((*string)(nil))
	if s.Type != "string" || !s.Nullable {
		t.Fatalf("pointer string = %+v", s)
	}
	if got := r.SchemaOf(nil); got.Type != "" {
		t.Fatalf("nil schema = %+v", got)
	}
	if got := r.SchemaOf(map[int]string{}); got.Type != "object" || got.AdditionalProperties == nil {
		t.Fatalf("non-string map = %+v", got)
	}
	if got := r.SchemaOf([]byte(nil)); got.Format != "byte" {
		t.Fatalf("byte slice = %+v", got)
	}
	if got := r.SchemaOf(json.RawMessage(nil)); got.Type != "" {
		t.Fatalf("raw message = %+v", got)
	}
}

func TestSchemaEmbeddedStruct(t *testing.T) {
	r := NewRegistry()
	r.SchemaOf(schemaEmbedded{})
	comp := r.Schemas()["schemaEmbedded"]
	if comp == nil {
		t.Fatalf("components = %v", keys(r.Schemas()))
	}
	if comp.Properties["id"] == nil || comp.Properties["title"] == nil {
		t.Fatalf("embedded fields not flattened: %v", keys(comp.Properties))
	}
}

func TestRegistryRegisterAndCollision(t *testing.T) {
	r := NewRegistry()
	first := r.Register("User", schemaAddress{})
	if first.Ref != "#/components/schemas/User" {
		t.Fatalf("first ref = %q", first.Ref)
	}
	again := r.Register("Other", schemaAddress{})
	if again.Ref != first.Ref {
		t.Fatalf("same type should reuse component: %q vs %q", again.Ref, first.Ref)
	}
	second := r.Register("User", schemaNode{})
	if second.Ref == first.Ref {
		t.Fatalf("different types must not share component: %q", second.Ref)
	}
	if !strings.Contains(second.Ref, "User") {
		t.Fatalf("collision ref = %q", second.Ref)
	}
}

func TestSchemaJSONShape(t *testing.T) {
	r := NewRegistry()
	data, err := json.Marshal(r.SchemaOf(schemaAddress{}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"$ref":"#/components/schemas/schemaAddress"`) {
		t.Fatalf("marshal = %s", data)
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
