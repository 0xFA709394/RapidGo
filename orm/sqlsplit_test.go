package orm

import (
	"strings"
	"testing"
)

func TestSplitSQL(t *testing.T) {
	source := `
-- line comment; with semicolon
CREATE TABLE t (name TEXT DEFAULT 'a;b', note TEXT DEFAULT "c;d");
INSERT INTO t VALUES ('it''s;ok', 'back\'slash;');
/* block; comment */
INSERT INTO t VALUES (` + "`x;y`" + `, 'z');
# mysql comment;
SELECT 1;
SELECT data #> '{a}' FROM t;
`
	statements := splitSQL(source)
	if len(statements) != 5 {
		t.Fatalf("statements (%d) = %#v", len(statements), statements)
	}
	for _, statement := range statements {
		if strings.Contains(statement, "--") || strings.Contains(statement, "block;") || strings.Contains(statement, "# mysql") {
			t.Fatalf("comment leaked into %q", statement)
		}
	}
	if !strings.Contains(statements[0], "'a;b'") || !strings.Contains(statements[0], `"c;d"`) {
		t.Fatalf("quoted semicolon split: %q", statements[0])
	}
	if !strings.Contains(statements[4], "#>") {
		t.Fatalf("postgres operator was treated as comment: %q", statements[4])
	}
}

func TestSplitSQLDollarQuoteAndComments(t *testing.T) {
	source := `CREATE FUNCTION f() RETURNS void AS $$
BEGIN
  PERFORM 1;
END;
$$ LANGUAGE plpgsql;
SELECT 1; -- trailing;
/* only comment */
`
	statements := splitSQL(source)
	if len(statements) != 2 {
		t.Fatalf("statements (%d) = %#v", len(statements), statements)
	}
	if !strings.Contains(statements[0], "PERFORM 1;") || !strings.Contains(statements[0], "LANGUAGE plpgsql") {
		t.Fatalf("dollar quote = %q", statements[0])
	}
	if statements[1] != "SELECT 1" {
		t.Fatalf("second = %q", statements[1])
	}
	if got := splitSQL("-- only; comment\n/* block; */\n"); len(got) != 0 {
		t.Fatalf("comment-only = %#v", got)
	}
}
