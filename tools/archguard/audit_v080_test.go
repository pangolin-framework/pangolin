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
	// MUST FLAG: top-level OR tautology bypasses deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL OR 1=1")
	// MUST FLAG: second UNION branch omits soft-delete filter.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL UNION ALL SELECT id FROM books")
	// MUST PASS: conjunctive deleted_at IS NULL with parenthesized OR sub-condition.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL AND (status = 'open' OR status = 'pending') ORDER BY id")
	// MUST PASS: both UNION branches filter deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE deleted_at IS NULL UNION SELECT id FROM books WHERE deleted_at IS NULL")
	// MUST PASS: both top-level OR branches retain deleted_at IS NULL.
	e.Query("SELECT id FROM books WHERE (tenant_id = $1 AND deleted_at IS NULL) OR (tenant_id = $2 AND deleted_at IS NULL)")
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
	if softCount != 2 {
		t.Fatalf("expected exactly 2 DATAFILTER_SOFT_DELETE_ESCAPE violations (OR tautology + unfiltered UNION), got %d: %+v", softCount, violations)
	}
}
