package archguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

// D-12: ArchGuard SoftDelete static check rejects top-level OR tautologies and
// unfiltered UNION branches while allowing valid conjunctive predicates with
// parenthesized OR sub-expressions.
func TestAuditD12SoftDeleteORTautologyAndUnionChecks(t *testing.T) {
	root := t.TempDir()
	full := filepath.Join(root, "modules", "catalog", "queries.go")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package catalog
type E interface{ Query(string) }

func cases(e E) {
	// MUST FLAG (1): top-level OR tautology bypasses deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL OR 1=1")
	// MUST FLAG (2): second UNION branch omits soft-delete filter.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL UNION ALL SELECT id FROM books")
	// MUST FLAG (3): parenthesized OR tautology.
	e.Query("SELECT id FROM books WHERE (deleted_at IS NULL OR 1=1)")
	// MUST FLAG (4): parenthesized OR tautology inside AND.
	e.Query("SELECT id FROM books WHERE (deleted_at IS NULL OR 1=1) AND tenant_id = $1")
	// MUST FLAG (5): string literal mimicking soft-delete predicate.
	e.Query("SELECT id FROM books WHERE note = 'deleted_at is null'")
	// MUST FLAG (6): escaped quote inside string literal mimicking soft-delete predicate.
	e.Query("SELECT id FROM books WHERE note = 'it''s deleted_at is null'")
	// MUST FLAG (7): SELECT-list subquery contains deleted_at IS NULL, outer query has none.
	e.Query("SELECT (SELECT id FROM other WHERE deleted_at IS NULL) FROM books")
	// MUST FLAG (8): WHERE EXISTS subquery filters other table, not outer books.
	e.Query("SELECT id FROM books WHERE EXISTS (SELECT 1 FROM other WHERE deleted_at IS NULL)")

	// MUST PASS: conjunctive deleted_at IS NULL with parenthesized OR sub-condition.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL AND (status = 'open' OR status = 'pending') ORDER BY id")
	// MUST PASS: both UNION branches filter deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL UNION SELECT id FROM books WHERE deleted_at IS NULL")
	// MUST PASS: both top-level OR branches retain deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE (tenant_id = $1 AND deleted_at IS NULL) OR (tenant_id = $2 AND deleted_at IS NULL)")
	// MUST PASS: JOIN ON enforces soft-delete without OR bypass.
	e.Query("SELECT b.id FROM orders o JOIN books b ON b.id = o.book_id AND b.deleted_at IS NULL WHERE o.tenant_id = $1")
}
`
	if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	violations, err := archguard.Check(archguard.Config{
		RootDir:          root,
		ModulePath:       "example.com/app",
		SoftDeleteTables: []string{"books"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	var softCount int
	for _, v := range violations {
		if v.Rule == "DATAFILTER_SOFT_DELETE_ESCAPE" {
			softCount++
		}
	}
	if softCount != 8 {
		t.Fatalf("expected exactly 8 DATAFILTER_SOFT_DELETE_ESCAPE violations, got %d: %+v", softCount, violations)
	}
}
