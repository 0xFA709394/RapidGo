package uuid

import (
	"strings"
	"testing"
)

func TestUUID(t *testing.T) {
	id := New()
	if id.Version() != 4 || id.IsNil() {
		t.Fatalf("id = %s version=%d", id, id.Version())
	}
	text := id.String()
	if len(text) != 36 || strings.Count(text, "-") != 4 {
		t.Fatalf("text = %s", text)
	}
	parsed, err := Parse(text)
	if err != nil || parsed != id {
		t.Fatalf("parse = %s %v", parsed, err)
	}
	if _, err := Parse("bad"); err == nil {
		t.Fatal("bad uuid should fail")
	}
	if NewString() == NewString() {
		t.Fatal("random uuid repeated")
	}
	space := New()
	v3 := NewMD5(space, "name")
	if v3.Version() != 3 {
		t.Fatalf("v3 = %s", v3)
	}
	if v3 != NewMD5(space, "name") {
		t.Fatal("v3 should be deterministic")
	}
	var scanned UUID
	if err := scanned.Scan(text); err != nil || scanned != id {
		t.Fatalf("scan = %s %v", scanned, err)
	}
	if value, _ := id.Value(); value != text {
		t.Fatalf("value = %v", value)
	}
	if _, err := id.MarshalText(); err != nil {
		t.Fatal(err)
	}
}
