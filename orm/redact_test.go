package orm

import (
	"strings"
	"testing"
)

func TestRedactSQL(t *testing.T) {
	query := `INSERT INTO users(name,password,note) VALUES('alice','sec\'ret','it''s ok')`
	redacted := RedactSQL(query)
	if strings.Contains(redacted, "alice") || strings.Contains(redacted, "sec") || strings.Contains(redacted, "ok") {
		t.Fatalf("sensitive SQL = %q", redacted)
	}
	if !strings.Contains(redacted, "INSERT INTO users(name,password,note) VALUES([REDACTED],[REDACTED],[REDACTED])") {
		t.Fatalf("redacted SQL = %q", redacted)
	}
}

func TestRedactSQLDollarQuotesAndParameters(t *testing.T) {
	for _, query := range []string{
		`SELECT $tag$secret$tag$`,
		`SELECT $$secret$$`,
	} {
		if got := RedactSQL(query); strings.Contains(got, "secret") {
			t.Fatalf("dollar-quoted SQL = %q", got)
		}
	}
	if got := RedactSQL(`SELECT * FROM users WHERE id = $1`); got != `SELECT * FROM users WHERE id = $1` {
		t.Fatalf("query parameter was changed: %q", got)
	}
}
