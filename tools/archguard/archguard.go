// Package archguard provides zero-dependency, go/ast-based architectural and
// SQL-safety guardrails for panGOlin framework and application repositories.
//
// Call archguard.Check(cfg) from a standard Go test (e.g. archguard_test.go) to
// fail CI immediately when code violates layer boundaries, bypasses UOW with
// direct pool/transaction calls, or executes raw SQL against soft-deletable
// tables without filtering deleted_at (unless explicitly annotated with an
// auditable escape hatch comment).
package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Violation describes one architectural or safety guardrail failure with an
// actionable remediation hint.
type Violation struct {
	Rule        string
	File        string
	Line        int
	Message     string
	Remediation string
}

func (v Violation) String() string {
	return fmt.Sprintf("[%s] %s:%d: %s (Fix: %s)", v.Rule, v.File, v.Line, v.Message, v.Remediation)
}

// Config controls which directory tree and rules archguard checks.
type Config struct {
	// RootDir is the directory to walk for .go files.
	RootDir string
	// ModulePath is the Go module path (used to identify internal layer paths).
	ModulePath string
	// SoftDeleteTables lists table names that carry a soft-delete column (e.g.
	// deleted_at). Raw SQL SELECT/UPDATE literals targeting these tables without
	// referencing SoftDeleteColumn (default "deleted_at") are flagged unless
	// annotated with //archguard:allow-soft-delete-escape.
	SoftDeleteTables []string
	// SoftDeleteColumn defaults to "deleted_at".
	SoftDeleteColumn string
	// AllowRawSQLDirs lists path prefixes (slash-separated, relative to RootDir)
	// permitted to call sql.Open / BeginTx / Pool (for example "cmd",
	// "persistence/database", "persistence/postgres", "persistence/mysql",
	// "persistence/sqlite", "persistence/migration").
	AllowRawSQLDirs []string
	// SkipDirs lists directory names to skip entirely (defaults include ".git",
	// "vendor", "node_modules", ".cache").
	SkipDirs []string
}

// DefaultAllowRawSQLDirs returns standard infrastructure paths allowed to
// manage raw DB pools or transactions.
func DefaultAllowRawSQLDirs() []string {
	return []string{
		"cmd",
		"persistence/database",
		"persistence/postgres",
		"persistence/mysql",
		"persistence/sqlite",
		"persistence/migration",
		"persistence/uow",
		"persistence/idempotency",
		"events/outbox",
		"events/inbox",
		"internal/scaffold",
		"internal/testkit",
	}
}

// Check scans Go source files under cfg.RootDir and returns all guardrail
// violations.
func Check(cfg Config) ([]Violation, error) {
	if strings.TrimSpace(cfg.RootDir) == "" {
		return nil, fmt.Errorf("archguard: RootDir is required")
	}
	softCol := strings.ToLower(strings.TrimSpace(cfg.SoftDeleteColumn))
	if softCol == "" {
		softCol = "deleted_at"
	}
	skipDirSet := map[string]struct{}{
		".git":         {},
		"vendor":       {},
		"node_modules": {},
		".cache":       {},
		"testdata":     {},
	}
	for _, d := range cfg.SkipDirs {
		skipDirSet[d] = struct{}{}
	}
	allowRaw := cfg.AllowRawSQLDirs
	if len(allowRaw) == 0 {
		allowRaw = DefaultAllowRawSQLDirs()
	}

	softTables := make([]string, 0, len(cfg.SoftDeleteTables))
	for _, t := range cfg.SoftDeleteTables {
		if trimmed := strings.ToLower(strings.TrimSpace(t)); trimmed != "" {
			softTables = append(softTables, trimmed)
		}
	}

	fset := token.NewFileSet()
	var violations []Violation

	err := filepath.WalkDir(cfg.RootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if _, skip := skipDirSet[d.Name()]; skip {
				return filepath.SkipDir
			}
			// Skip nested Go sub-modules (they can run their own archguard check).
			if path != cfg.RootDir {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		rel, err := filepath.Rel(cfg.RootDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)

		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("archguard parse %s: %w", relSlash, err)
		}

		checkImports(fset, file, relSlash, cfg.ModulePath, &violations)
		if !isUnderAnyPrefix(relSlash, allowRaw) {
			checkRawDBAndSQL(fset, file, relSlash, softTables, softCol, &violations)
		}
		return nil
	})
	return violations, err
}

func isUnderAnyPrefix(relSlash string, prefixes []string) bool {
	for _, p := range prefixes {
		clean := strings.Trim(filepath.ToSlash(p), "/")
		if clean == "" {
			continue
		}
		if relSlash == clean || strings.HasPrefix(relSlash, clean+"/") {
			return true
		}
	}
	return false
}

func checkImports(fset *token.FileSet, file *ast.File, relSlash, modulePath string, out *[]Violation) {
	isDomain := relSlash == "domain" || strings.HasPrefix(relSlash, "domain/") || strings.Contains(relSlash, "/domain/")
	isApplication := relSlash == "application" || strings.HasPrefix(relSlash, "application/") || strings.Contains(relSlash, "/application/")
	isExample := strings.HasPrefix(relSlash, "examples/")

	for _, spec := range file.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		line := fset.Position(spec.Pos()).Line

		// Rule: framework production packages must never import examples/.
		if !isExample && (strings.Contains(imp, "/examples/") || strings.HasSuffix(imp, "/examples")) {
			*out = append(*out, Violation{
				Rule:        "LAYER_NO_EXAMPLES_IMPORT",
				File:        relSlash,
				Line:        line,
				Message:     fmt.Sprintf("production package imports example package %q", imp),
				Remediation: "keep examples/ strictly downstream; move shared contracts to a framework port package",
			})
		}

		// Rule: domain packages must stay pure (no runtime, HTTP, DB, or persistence).
		if isDomain && isForbiddenInDomain(imp, modulePath) {
			*out = append(*out, Violation{
				Rule:        "LAYER_DOMAIN_PURITY",
				File:        relSlash,
				Line:        line,
				Message:     fmt.Sprintf("domain package imports infrastructure/transport package %q", imp),
				Remediation: "keep domain pure (stdlib + domain primitives only); invert dependencies via ports",
			})
		}

		// Rule: application packages must not import concrete DB drivers or HTTP adapters.
		if isApplication && isForbiddenInApplication(imp, modulePath) {
			*out = append(*out, Violation{
				Rule:        "LAYER_APPLICATION_BOUNDARY",
				File:        relSlash,
				Line:        line,
				Message:     fmt.Sprintf("application package imports concrete adapter/driver %q", imp),
				Remediation: "depend on domain/application ports and persistence/uow instead of concrete DB drivers or transport adapters",
			})
		}
	}
}

func isForbiddenInDomain(imp, modulePath string) bool {
	if imp == "database/sql" || imp == "net/http" {
		return true
	}
	for _, bad := range []string{
		"github.com/jackc/pgx",
		"github.com/go-sql-driver/mysql",
		"modernc.org/sqlite",
		"github.com/nats-io/nats.go",
	} {
		if strings.HasPrefix(imp, bad) {
			return true
		}
	}
	if modulePath != "" && strings.HasPrefix(imp, modulePath+"/") {
		sub := strings.TrimPrefix(imp, modulePath+"/")
		for _, layer := range []string{"persistence/", "transport/", "kernel/runtime", "events/nats"} {
			if strings.HasPrefix(sub, layer) {
				return true
			}
		}
	}
	return false
}

func isForbiddenInApplication(imp, modulePath string) bool {
	if imp == "database/sql" {
		return true
	}
	for _, bad := range []string{
		"github.com/jackc/pgx",
		"github.com/go-sql-driver/mysql",
		"modernc.org/sqlite",
	} {
		if strings.HasPrefix(imp, bad) {
			return true
		}
	}
	if modulePath != "" && strings.HasPrefix(imp, modulePath+"/") {
		sub := strings.TrimPrefix(imp, modulePath+"/")
		for _, layer := range []string{"transport/http", "persistence/postgres", "persistence/mysql", "persistence/sqlite"} {
			if strings.HasPrefix(sub, layer) {
				return true
			}
		}
	}
	return false
}

func hasDirectiveNearLine(fset *token.FileSet, comments []*ast.CommentGroup, line int, directive string) bool {
	for _, cg := range comments {
		for _, c := range cg.List {
			cLine := fset.Position(c.Pos()).Line
			if cLine >= line-2 && cLine <= line && strings.Contains(c.Text, directive) {
				return true
			}
		}
	}
	return false
}

func checkRawDBAndSQL(
	fset *token.FileSet,
	file *ast.File,
	relSlash string,
	softTables []string,
	softCol string,
	out *[]Violation,
) {
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		line := fset.Position(call.Pos()).Line
		method := sel.Sel.Name

		// Rule: forbid direct sql.Open, pgxpool.New, Begin, BeginTx, Pool outside infra.
		if ident, isIdent := sel.X.(*ast.Ident); isIdent {
			if (ident.Name == "sql" && method == "Open") || (ident.Name == "pgxpool" && (method == "New" || method == "NewWithConfig")) {
				if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
					*out = append(*out, Violation{
						Rule:        "UOW_NO_RAW_DB_OPEN",
						File:        relSlash,
						Line:        line,
						Message:     fmt.Sprintf("direct %s.%s call bypasses panGOlin resource lifecycle and UOW", ident.Name, method),
						Remediation: "inject persistence/database.Resource via DI and obtain executors with database.Current(ctx) inside uow.Within",
					})
				}
			}
		}
		if method == "BeginTx" || method == "Pool" {
			if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
				*out = append(*out, Violation{
					Rule:        "UOW_NO_BYPASS",
					File:        relSlash,
					Line:        line,
					Message:     fmt.Sprintf("direct .%s() call bypasses UnitOfWorkManager transaction and RLS guards", method),
					Remediation: "use UnitOfWorkManager.Within(ctx, opts, fn) and database.Current(ctx); if truly infrastructure-only, annotate with //archguard:allow-raw-sql reason=...",
				})
			}
		}

		// Rule: seed files must stay dialect-neutral and entity-first (no hardcoded
		// dialect-specific INSERT/ON CONFLICT/INSERT OR IGNORE raw SQL).
		if strings.Contains(strings.ToLower(relSlash), "seed") && isQueryMethod(method) {
			for _, arg := range call.Args {
				lit, ok := arg.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				sqlText, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				lower := strings.ToLower(sqlText)
				if strings.Contains(lower, "on conflict") ||
					strings.Contains(lower, "insert ignore") ||
					strings.Contains(lower, "insert or ignore") ||
					(strings.Contains(lower, "insert into") && strings.Contains(lower, "$1")) {
					if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-dialect-sql") {
						*out = append(*out, Violation{
							Rule:        "SEED_NO_DIALECT_SQL",
							File:        relSlash,
							Line:        line,
							Message:     "seeder contains hardcoded dialect-specific SQL",
							Remediation: "use seed.EnsureEntities[T, K] with a typed Repository Port (or database.EntityMeta[T]) so seeding stays entity-safe and portable across PostgreSQL, MySQL, and SQLite",
						})
					}
				}
			}
		}

		// Rule: raw SQL targeting soft-deletable tables must reference softCol
		// (or use QuerySpec / persistence/bob ContextualMods).
		if len(softTables) > 0 && isQueryMethod(method) {
			for _, arg := range call.Args {
				lit, ok := arg.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				sqlText, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				lower := strings.ToLower(sqlText)
				if !(strings.Contains(lower, "select ") || strings.Contains(lower, "update ")) {
					continue
				}
				for _, tbl := range softTables {
					if sqlReferencesTable(lower, tbl) && !strings.Contains(lower, softCol) {
						if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-soft-delete-escape") {
							*out = append(*out, Violation{
								Rule:        "DATAFILTER_SOFT_DELETE_ESCAPE",
								File:        relSlash,
								Line:        line,
								Message:     fmt.Sprintf("raw SQL against soft-deletable table %q does not reference %q", tbl, softCol),
								Remediation: "use database.QuerySpec or persistence/bob ContextualSoftDeleteMod, or add an explicit //archguard:allow-soft-delete-escape reason=... comment",
							})
						}
					}
				}
			}
		}
		return true
	})
}

func isQueryMethod(name string) bool {
	switch name {
	case "Query", "QueryRow", "QueryWrite", "QueryRowWrite", "Exec", "QueryContext", "ExecContext":
		return true
	default:
		return false
	}
}

func sqlReferencesTable(lowerSQL, table string) bool {
	for _, kw := range []string{"from " + table, "from \"" + table + "\"", "from `" + table + "`", "join " + table, "update " + table, "update \"" + table + "\"", "update `" + table + "`"} {
		if strings.Contains(lowerSQL, kw) {
			return true
		}
	}
	return false
}
