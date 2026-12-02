package archguard_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchguardDetectsViolationsAndHonorsEscapeHatches(t *testing.T) {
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

	write("domain/book.go", `package domain
import (
	_ "database/sql"
	_ "net/http"
	_ "example.com/app/persistence/postgres"
)
type Book struct{}
`)
	write("application/service.go", `package application
import (
	_ "net/http"
	_ "example.com/app/persistence/mysql"
	_ "github.com/jackc/pgx/v5"
)
type Service struct{}
`)
	write("modules/catalog/repo.go", `package catalog
import "database/sql"
type E interface{ Query(string) }
func bad(e E, db *sql.DB) {
	_, _ = sql.Open("sqlite", ":memory:")
	_, _ = db.BeginTx(nil, nil)
	e.Query("SELECT id FROM books WHERE tenant_id = $1")
}
func allowed(e E) {
	//archguard:allow-soft-delete-escape reason=admin audit report
	e.Query("SELECT id FROM books WHERE tenant_id = $1")
}
`)

	write("modules/catalog/seed.go", `package catalog
type E interface{ Exec(string) }
func badSeed(e E) {
	e.Exec("INSERT INTO categories(code) VALUES ($1) ON CONFLICT DO NOTHING")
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

	gotRules := map[string]int{}
	for _, v := range violations {
		gotRules[v.Rule]++
		if v.String() == "" || v.Remediation == "" {
			t.Fatalf("violation missing string/remediation: %s", v.String())
		}
	}
	if gotRules["LAYER_DOMAIN_PURITY"] != 3 {
		t.Fatalf("expected 3 LAYER_DOMAIN_PURITY, got %+v", gotRules)
	}
	if gotRules["LAYER_APPLICATION_BOUNDARY"] != 2 {
		t.Fatalf("expected 2 LAYER_APPLICATION_BOUNDARY, got %+v", gotRules)
	}
	if gotRules["UOW_NO_RAW_DB_OPEN"] != 1 {
		t.Fatalf("expected 1 UOW_NO_RAW_DB_OPEN, got %+v", gotRules)
	}
	if gotRules["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("expected 1 UOW_NO_BYPASS, got %+v", gotRules)
	}
	if gotRules["DATAFILTER_SOFT_DELETE_ESCAPE"] != 1 {
		t.Fatalf("expected 1 DATAFILTER_SOFT_DELETE_ESCAPE (escape hatch should suppress second), got %+v", gotRules)
	}
	if gotRules["SEED_NO_DIALECT_SQL"] != 1 {
		t.Fatalf("expected 1 SEED_NO_DIALECT_SQL, got %+v", gotRules)
	}
}

func TestFrameworkRepositorySelfCheck(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	violations, err := archguard.Check(archguard.Config{
		RootDir:    repoRoot,
		ModulePath: "github.com/pangolin-framework/pangolin",
		SkipDirs:   []string{"docs"},
		AllowRawSQLDirs: append(archguard.DefaultAllowRawSQLDirs(),
			"examples",
			"events/postgres",
			"modules/organization",
			"modules/realtime",
			"platform/jobs",
			"platform/settings",
			"platform/audit",
		),
	})
	if err != nil {
		t.Fatalf("self-check failed: %v", err)
	}
	if len(violations) > 0 {
		var lines []string
		for _, v := range violations {
			lines = append(lines, v.String())
		}
		t.Fatalf("framework archguard self-check found violations:\n%s", strings.Join(lines, "\n"))
	}
}
