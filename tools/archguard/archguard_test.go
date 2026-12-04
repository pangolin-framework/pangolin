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
	write("modules/objecttags/bad.go", `package objecttags
import _ "example.com/app/modules/sharelink"
`)
	write("modules/objecttags/sharelink/ok.go", `package sharelink
import _ "example.com/app/modules/sharelink"
`)
	write("modules/objectversioning/bad.go", `package objectversioning
import _ "example.com/app/platform/blob"
`)
	write("modules/objectversioning/blob/ok.go", `package blob
import _ "example.com/app/platform/blob"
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
	if gotRules["MODULE_BRIDGE_ISOLATION"] != 2 {
		t.Fatalf("expected 2 MODULE_BRIDGE_ISOLATION, got %+v", gotRules)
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

func TestArchguardSQLCommentsPermissionsI18nAndEdges(t *testing.T) {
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

	write("modules/demo/handler.go", `package demo
import (
	"context"
	"database/sql"
	"example.com/app/security/policy"
)

const (
	permConst = "demo.undef.const"
	i18nRes   = "demo"
	i18nKey   = "missing.key"
)

type Embedded struct {
	*sql.DB
}

type Authz interface {
	Authorize(context.Context, string) error
}
type ScopeProv interface {
	Authorize(context.Context, any, string) error
}
type Localizer interface {
	Localize(context.Context, string, string) string
	T(context.Context, string, string) string
}
type Q interface {
	Query(string)
}

func RequirePermission(string) {}

func (emb *Embedded) exercise(ctx context.Context, a Authz, sp ScopeProv, loc Localizer, q Q) {
	_ = policy.Require(ctx, nil, "demo.undef.req")
	_ = a.Authorize(ctx, permConst)
	_ = sp.Authorize(ctx, nil, "demo.undef.scope")
	RequirePermission("demo.undef.fn")
	//archguard:allow-dynamic-permission reason=dynamic check
	_ = a.Authorize(ctx, "demo.allowed.dyn")

	_ = loc.Localize(ctx, i18nRes, i18nKey)
	_ = loc.T(ctx, "demo", "ok.key")
	//archguard:allow-dynamic-i18n reason=dynamic key
	_ = loc.T(ctx, "demo", "dyn.key")

	// Comments containing deleted_at must be stripped; escaped quotes preserved.
	q.Query("SELECT 'it''s fine' FROM books -- WHERE deleted_at IS NULL\n/* AND deleted_at IS NULL */")
	// JOIN ON predicate with deleted_at IS NULL satisfies soft-delete check.
	q.Query("SELECT a.id FROM orders a JOIN books b ON b.id = a.book_id AND b.deleted_at IS NULL")
	// Embedded *sql.DB bypass detection.
	_, _ = emb.DB.BeginTx(ctx, nil)
}
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:            root,
		ModulePath:         "example.com/app",
		SoftDeleteTables:   []string{"books"},
		DefinedPermissions: []string{"demo.ok"},
		DefinedI18nKeys:    []string{"demo:ok.key"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	counts := map[string]int{}
	for _, v := range violations {
		counts[v.Rule]++
	}
	if counts["PERMISSION_UNDEFINED"] != 4 {
		t.Fatalf("expected 4 PERMISSION_UNDEFINED, got %+v (%v)", counts, violations)
	}
	if counts["I18N_KEY_MISSING"] != 1 {
		t.Fatalf("expected 1 I18N_KEY_MISSING, got %+v (%v)", counts, violations)
	}
	if counts["DATAFILTER_SOFT_DELETE_ESCAPE"] != 1 {
		t.Fatalf("expected 1 DATAFILTER_SOFT_DELETE_ESCAPE (comment stripped, JOIN ON accepted), got %+v (%v)", counts, violations)
	}
	if counts["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("expected 1 UOW_NO_BYPASS on embedded *sql.DB, got %+v (%v)", counts, violations)
	}

	// Empty RootDir error path.
	if _, err := archguard.Check(archguard.Config{}); err == nil {
		t.Fatal("expected error for empty RootDir")
	}
}
