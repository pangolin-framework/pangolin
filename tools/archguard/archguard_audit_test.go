package archguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestPGL004AndPGL005SemanticAndSoftDeleteRegressions(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	// PGL-004: aliased sql import, function value, unrelated Pool()/BeginTx(), escape hatch missing reason.
	write("modules/orders/repo.go", `package orders
import dbsql "database/sql"

type WorkerPool struct{}
func (WorkerPool) Pool() int { return 4 }

type CustomTx struct{}
func (CustomTx) BeginTx() error { return nil }

func cases(db *dbsql.DB, wp WorkerPool, ct CustomTx) {
	_, _ = dbsql.Open("sqlite", ":memory:") // MUST flag UOW_NO_RAW_DB_OPEN
	openFn := dbsql.Open                    // MUST flag UOW_NO_RAW_DB_OPEN (function value)
	_, _ = openFn("sqlite", ":memory:")
	_ = wp.Pool()                           // MUST NOT flag (unrelated type)
	_ = ct.BeginTx()                        // MUST NOT flag (unrelated type)
	//archguard:allow-raw-sql
	_, _ = db.BeginTx(nil, nil)             // MUST flag (missing reason=)
}
`)

	// PGL-005: SELECT column deleted_at without WHERE predicate, SQL comment bypass, schema-qualified table.
	write("modules/catalog/queries.go", `package catalog
type E interface{ Query(string) }

func badQueries(e E) {
	e.Query("SELECT id, deleted_at FROM books WHERE tenant_id = $1")                  // MUST flag (projection only, no WHERE predicate)
	e.Query("SELECT id FROM books /* deleted_at IS NULL */ WHERE tenant_id = $1")     // MUST flag (comment only)
	e.Query("SELECT id FROM app.books WHERE tenant_id = $1")                          // MUST flag (schema-qualified table)
	e.Query("SELECT id FROM books b WHERE b.tenant_id = $1 AND b.deleted_at IS NULL") // MUST PASS
}
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:          root,
		ModulePath:       "example.com/app",
		SoftDeleteTables: []string{"books"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}

	rules := map[string]int{}
	for _, v := range violations {
		rules[v.Rule]++
	}
	if rules["UOW_NO_RAW_DB_OPEN"] != 2 {
		t.Fatalf("PGL-004 REPRODUCED: expected 2 UOW_NO_RAW_DB_OPEN (alias + func value), got %d (%v)", rules["UOW_NO_RAW_DB_OPEN"], violations)
	}
	if rules["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("PGL-004 REPRODUCED: expected exactly 1 UOW_NO_BYPASS (db.BeginTx without reason; no false positives on WorkerPool/CustomTx), got %d (%v)", rules["UOW_NO_BYPASS"], violations)
	}
	if rules["DATAFILTER_SOFT_DELETE_ESCAPE"] != 3 {
		t.Fatalf("PGL-005 REPRODUCED: expected 3 DATAFILTER_SOFT_DELETE_ESCAPE (projection, comment, schema-qualified), got %d (%v)", rules["DATAFILTER_SOFT_DELETE_ESCAPE"], violations)
	}
}
