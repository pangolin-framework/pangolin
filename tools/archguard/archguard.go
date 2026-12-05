// Package archguard provides zero-dependency, Go stdlib (go/ast + import/type
// semantic analysis) architectural and SQL-safety guardrails for panGOlin
// framework and application repositories.
//
// Call archguard.Check(cfg) from a standard Go test (e.g. archguard_test.go) to
// fail CI immediately when code violates layer boundaries, bypasses UOW with
// direct DB pool/transaction calls (including aliased imports and function/method
// values), executes raw SQL literals against soft-deletable tables without a
// WHERE/ON deleted_at predicate, or embeds dialect-specific SQL in seeders.
//
// Capability boundaries: ArchGuard is a defense-in-depth static guardrail, NOT
// a substitute for runtime UOW enforcement or PostgreSQL FORCE RLS. Dynamic SQL
// constructed at runtime across functions cannot be fully proven statically and
// should instead use persistence/database.EntityMeta[T] or persistence/bob
// ContextualMods.
package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	// a WHERE/ON predicate on SoftDeleteColumn (default "deleted_at") are flagged
	// unless annotated with //archguard:allow-soft-delete-escape reason=...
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
	// DefinedPermissions, when non-empty, enables static undefined permission
	// code checking (rule PERMISSION_UNDEFINED) across calls to policy.Require,
	// Authorizer.Authorize, and RequirePermission. Populate it directly from
	// policy.Registry.Codes().
	DefinedPermissions []string
	// DefinedI18nKeys, when non-empty, enables build-time missing translation
	// key checking (rule I18N_KEY_MISSING) across calls to Localize(ctx, res, key)
	// and T(ctx, res, key). Populate it directly from i18n.Manager.Keys()
	// ("resource:key" entries).
	DefinedI18nKeys []string
	// EnforceModuleContracts, when true, enforces panGOlin module-contract
	// compliance across user business modules under ModuleRootDirs (default:
	// ["modules"]). It catches plain-Go folder splitting that omits
	// ModuleMetadata(), dead modules never wired via module.Of[...] or root
	// instantiation (escape: //archguard:allow-unregistered-module reason=...),
	// cross-module imports of private subpackages, and Export(...) of
	// infrastructure/database adapters or *Repository/*DAO ports.
	EnforceModuleContracts bool
	// ModuleRootDirs lists top-level directories containing user business
	// modules when EnforceModuleContracts is enabled. Defaults to ["modules"].
	ModuleRootDirs []string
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

type parsedFile struct {
	relSlash string
	dir      string
	file     *ast.File
	imports  map[string]string // local ident -> canonical import path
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
	byDir := map[string][]parsedFile{}
	var dirOrder []string

	err := filepath.WalkDir(cfg.RootDir, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if _, skip := skipDirSet[d.Name()]; skip {
				return filepath.SkipDir
			}
			// Skip nested Go sub-modules (they run their own archguard check).
			if filePath != cfg.RootDir {
				if _, err := os.Stat(filepath.Join(filePath, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		rel, err := filepath.Rel(cfg.RootDir, filePath)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		dirKey := path.Dir(relSlash)

		file, err := parser.ParseFile(fset, filePath, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("archguard parse %s: %w", relSlash, err)
		}
		if _, exists := byDir[dirKey]; !exists {
			dirOrder = append(dirOrder, dirKey)
		}
		byDir[dirKey] = append(byDir[dirKey], parsedFile{
			relSlash: relSlash,
			dir:      dirKey,
			file:     file,
			imports:  buildImportMap(file),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	definedPerms := map[string]struct{}{}
	for _, p := range cfg.DefinedPermissions {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			definedPerms[trimmed] = struct{}{}
		}
	}
	definedI18n := map[string]struct{}{}
	for _, k := range cfg.DefinedI18nKeys {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			definedI18n[trimmed] = struct{}{}
		}
	}

	for _, dirKey := range dirOrder {
		files := byDir[dirKey]
		pkgTypes := collectPackageTypeEnv(files, cfg.ModulePath)
		pkgConsts := collectPackageStringConsts(files)
		for _, pf := range files {
			checkImports(fset, pf.file, pf.relSlash, cfg.ModulePath, &violations)
			if !isUnderAnyPrefix(pf.relSlash, allowRaw) {
				checkRawDBAndSQL(fset, pf, pkgTypes, cfg.ModulePath, softTables, softCol, &violations)
			}
			if len(definedPerms) > 0 {
				checkUndefinedPermissions(fset, pf, pkgConsts, cfg.ModulePath, definedPerms, &violations)
			}
			if len(definedI18n) > 0 {
				checkMissingI18nKeys(fset, pf, pkgConsts, definedI18n, &violations)
			}
		}
	}
	if cfg.EnforceModuleContracts {
		modRoots := cfg.ModuleRootDirs
		if len(modRoots) == 0 {
			modRoots = []string{"modules"}
		}
		checkModuleContracts(fset, byDir, dirOrder, cfg.ModulePath, modRoots, &violations)
	}
	return violations, nil
}

func buildImportMap(file *ast.File) map[string]string {
	m := map[string]string{}
	for _, spec := range file.Imports {
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || impPath == "" {
			continue
		}
		if spec.Name != nil {
			name := spec.Name.Name
			if name == "_" || name == "." {
				continue
			}
			m[name] = impPath
			continue
		}
		m[defaultImportLocalName(impPath)] = impPath
	}
	return m
}

func defaultImportLocalName(impPath string) string {
	base := path.Base(impPath)
	// Handle major version suffixes like github.com/jackc/pgx/v5 -> pgx.
	if len(base) >= 2 && base[0] == 'v' {
		if _, err := strconv.Atoi(base[1:]); err == nil {
			parent := path.Base(path.Dir(impPath))
			if parent != "" && parent != "." && parent != "/" {
				return parent
			}
		}
	}
	return base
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

		// Rule: optional business modules (objecttags, objectversioning) must stay
		// strictly decoupled from sibling optional modules outside dedicated bridge packages.
		if msg, rem := checkModuleBridgeIsolation(relSlash, imp, modulePath); msg != "" {
			*out = append(*out, Violation{
				Rule:        "MODULE_BRIDGE_ISOLATION",
				File:        relSlash,
				Line:        line,
				Message:     msg,
				Remediation: rem,
			})
		}
	}
}

func checkModuleBridgeIsolation(relSlash, imp, modulePath string) (string, string) {
	prefix := strings.TrimSuffix(modulePath, "/")
	if prefix == "" {
		return "", ""
	}
	inObjectTagsCore := (relSlash == "modules/objecttags" || strings.HasPrefix(relSlash, "modules/objecttags/")) &&
		!strings.HasPrefix(relSlash, "modules/objecttags/sharelink/")
	if inObjectTagsCore {
		for _, forbidden := range []string{
			prefix + "/modules/sharelink",
			prefix + "/modules/objectversioning",
			prefix + "/platform/blob",
		} {
			if imp == forbidden || strings.HasPrefix(imp, forbidden+"/") {
				return fmt.Sprintf("objecttags core imports sibling optional module %q", imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/objecttags/sharelink)"
			}
		}
	}

	inObjectVersioningCore := (relSlash == "modules/objectversioning" || strings.HasPrefix(relSlash, "modules/objectversioning/")) &&
		!strings.HasPrefix(relSlash, "modules/objectversioning/blob/")
	if inObjectVersioningCore {
		for _, forbidden := range []string{
			prefix + "/platform/blob",
			prefix + "/modules/objecttags",
			prefix + "/modules/sharelink",
		} {
			if imp == forbidden || strings.HasPrefix(imp, forbidden+"/") {
				return fmt.Sprintf("objectversioning core imports sibling optional module %q", imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/objectversioning/blob)"
			}
		}
	}
	return "", ""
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

// hasDirectiveNearLine requires both the directive token AND a non-empty
// reason=<text> justification so escape hatches are always auditable.
func hasDirectiveNearLine(fset *token.FileSet, comments []*ast.CommentGroup, line int, directive string) bool {
	for _, cg := range comments {
		for _, c := range cg.List {
			cLine := fset.Position(c.Pos()).Line
			if cLine >= line-2 && cLine <= line && strings.Contains(c.Text, directive) {
				idx := strings.Index(c.Text, "reason=")
				if idx >= 0 {
					reason := strings.TrimSpace(c.Text[idx+len("reason="):])
					reason = strings.TrimSuffix(reason, "*/")
					if strings.TrimSpace(reason) != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

// packageTypeEnv tracks package-level struct fields and type aliases resolved
// to whether they represent a concrete DB handle/pool type.
type packageTypeEnv struct {
	structFields map[string]map[string]typeKind // structName -> fieldName -> kind
	pkgVars      map[string]typeKind            // pkgVarName -> kind
}

type typeKind uint8

const (
	typeUnknown typeKind = iota
	typeNonDB
	typeDBHandle // *sql.DB, *sql.Conn, *pgxpool.Pool, *pgx.Conn, *database.SQLResource, *postgres.Resource, etc.
)

func isDBPackage(impPath, modulePath string) bool {
	if impPath == "database/sql" {
		return true
	}
	if strings.HasPrefix(impPath, "github.com/jackc/pgx") {
		return true
	}
	if modulePath != "" && strings.HasPrefix(impPath, modulePath+"/") {
		sub := strings.TrimPrefix(impPath, modulePath+"/")
		for _, p := range []string{"persistence/database", "persistence/postgres", "persistence/mysql", "persistence/sqlite"} {
			if sub == p {
				return true
			}
		}
	}
	return false
}

func isRawDBOpenTarget(impPath, selName string) bool {
	if impPath == "database/sql" && (selName == "Open" || selName == "OpenDB") {
		return true
	}
	if strings.HasPrefix(impPath, "github.com/jackc/pgx") && strings.HasSuffix(impPath, "/pgxpool") && (selName == "New" || selName == "NewWithConfig") {
		return true
	}
	return false
}

func classifyTypeExpr(expr ast.Expr, imports map[string]string, modulePath string) typeKind {
	if expr == nil {
		return typeUnknown
	}
	switch t := expr.(type) {
	case *ast.StarExpr:
		return classifyTypeExpr(t.X, imports, modulePath)
	case *ast.SelectorExpr:
		if pkgIdent, ok := t.X.(*ast.Ident); ok {
			if impPath, exists := imports[pkgIdent.Name]; exists {
				if isDBPackage(impPath, modulePath) {
					return typeDBHandle
				}
				return typeNonDB
			}
		}
		return typeUnknown
	case *ast.Ident:
		// Built-in or local package named type (resolved further if struct).
		return typeNonDB
	case *ast.InterfaceType:
		if t.Methods != nil {
			for _, m := range t.Methods.List {
				for _, n := range m.Names {
					if n.Name == "BeginTx" {
						// Check whether signature looks like database/sql or pgx BeginTx (2 args: context + tx options).
						if ft, ok := m.Type.(*ast.FuncType); ok && ft.Params != nil && len(ft.Params.List) >= 2 {
							return typeDBHandle
						}
					}
				}
			}
		}
		return typeNonDB
	default:
		return typeNonDB
	}
}

func collectPackageTypeEnv(files []parsedFile, modulePath string) packageTypeEnv {
	env := packageTypeEnv{
		structFields: map[string]map[string]typeKind{},
		pkgVars:      map[string]typeKind{},
	}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					st, ok := s.Type.(*ast.StructType)
					if !ok || st.Fields == nil {
						continue
					}
					fields := env.structFields[s.Name.Name]
					if fields == nil {
						fields = map[string]typeKind{}
						env.structFields[s.Name.Name] = fields
					}
					for _, f := range st.Fields.List {
						tk := classifyTypeExpr(f.Type, pf.imports, modulePath)
						if len(f.Names) == 0 {
							// Embedded field.
							if name := embeddedFieldName(f.Type); name != "" {
								fields[name] = tk
							}
							continue
						}
						for _, n := range f.Names {
							fields[n.Name] = tk
						}
					}
				case *ast.ValueSpec:
					if s.Type != nil {
						tk := classifyTypeExpr(s.Type, pf.imports, modulePath)
						for _, n := range s.Names {
							env.pkgVars[n.Name] = tk
						}
					}
				}
			}
		}
	}
	return env
}

func embeddedFieldName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return embeddedFieldName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func checkRawDBAndSQL(
	fset *token.FileSet,
	pf parsedFile,
	pkgEnv packageTypeEnv,
	modulePath string,
	softTables []string,
	softCol string,
	out *[]Violation,
) {
	file := pf.file
	relSlash := pf.relSlash
	imports := pf.imports
	reportedOpenPos := map[token.Pos]bool{}
	reportedBypassPos := map[token.Pos]bool{}

	// Inspect each function body with its own local variable/receiver type table.
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		localTypes := map[string]typeKind{}
		localStructType := map[string]string{}
		for k, v := range pkgEnv.pkgVars {
			localTypes[k] = v
		}
		recordFieldList := func(fl *ast.FieldList) {
			if fl == nil {
				return
			}
			for _, f := range fl.List {
				tk := classifyTypeExpr(f.Type, imports, modulePath)
				stName := receiverTypeName(f.Type)
				for _, n := range f.Names {
					localTypes[n.Name] = tk
					if stName != "" {
						localStructType[n.Name] = stName
					}
				}
			}
		}
		recordFieldList(fn.Recv)
		if fn.Type != nil {
			recordFieldList(fn.Type.Params)
			recordFieldList(fn.Type.Results)
		}

		inspectStmtBlock(fset, pf, fn.Body, pkgEnv, localTypes, localStructType, modulePath, softTables, softCol, reportedOpenPos, reportedBypassPos, out)
	}

	// Also inspect package-level var initializers (e.g. var openDB = dbsql.Open).
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, val := range vs.Values {
				ast.Inspect(val, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if ident, isIdent := sel.X.(*ast.Ident); isIdent {
						if impPath, imported := imports[ident.Name]; imported && isRawDBOpenTarget(impPath, sel.Sel.Name) {
							if !reportedOpenPos[sel.Pos()] {
								reportedOpenPos[sel.Pos()] = true
								line := fset.Position(sel.Pos()).Line
								if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
									*out = append(*out, Violation{
										Rule:        "UOW_NO_RAW_DB_OPEN",
										File:        relSlash,
										Line:        line,
										Message:     fmt.Sprintf("direct %s.%s reference (%s) bypasses panGOlin resource lifecycle and UOW", ident.Name, sel.Sel.Name, impPath),
										Remediation: "inject persistence/database.Resource via DI and obtain executors with database.Current(ctx) inside uow.Within",
									})
								}
							}
						}
					}
					return true
				})
			}
		}
	}
}

func resolveExprKind(
	expr ast.Expr,
	imports map[string]string,
	pkgEnv packageTypeEnv,
	localTypes map[string]typeKind,
	localStructType map[string]string,
	modulePath string,
) typeKind {
	switch e := expr.(type) {
	case *ast.Ident:
		if tk, ok := localTypes[e.Name]; ok {
			return tk
		}
		return typeUnknown
	case *ast.SelectorExpr:
		// Struct field access like s.db or s.resource.
		if baseIdent, ok := e.X.(*ast.Ident); ok {
			if stName, ok := localStructType[baseIdent.Name]; ok {
				if fields, ok := pkgEnv.structFields[stName]; ok {
					if tk, ok := fields[e.Sel.Name]; ok {
						return tk
					}
				}
			}
		}
		return typeUnknown
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok {
				if impPath, ok := imports[ident.Name]; ok && isDBPackage(impPath, modulePath) {
					return typeDBHandle
				}
			}
			if sel.Sel.Name == "Pool" {
				if resolveExprKind(sel.X, imports, pkgEnv, localTypes, localStructType, modulePath) == typeDBHandle {
					return typeDBHandle
				}
			}
		}
		return typeUnknown
	default:
		return typeUnknown
	}
}

func inspectStmtBlock(
	fset *token.FileSet,
	pf parsedFile,
	node ast.Node,
	pkgEnv packageTypeEnv,
	localTypes map[string]typeKind,
	localStructType map[string]string,
	modulePath string,
	softTables []string,
	softCol string,
	reportedOpenPos map[token.Pos]bool,
	reportedBypassPos map[token.Pos]bool,
	out *[]Violation,
) {
	file := pf.file
	relSlash := pf.relSlash
	imports := pf.imports

	// First pass: capture local variable declarations and short assignments inside the function.
	ast.Inspect(node, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.ValueSpec:
			if stmt.Type != nil {
				tk := classifyTypeExpr(stmt.Type, imports, modulePath)
				stName := receiverTypeName(stmt.Type)
				for _, ident := range stmt.Names {
					localTypes[ident.Name] = tk
					if stName != "" {
						localStructType[ident.Name] = stName
					}
				}
			}
		case *ast.AssignStmt:
			if len(stmt.Lhs) == len(stmt.Rhs) {
				for i, lhs := range stmt.Lhs {
					ident, ok := lhs.(*ast.Ident)
					if !ok || ident.Name == "_" {
						continue
					}
					tk := resolveExprKind(stmt.Rhs[i], imports, pkgEnv, localTypes, localStructType, modulePath)
					if tk != typeUnknown {
						localTypes[ident.Name] = tk
					}
				}
			} else if len(stmt.Rhs) == 1 {
				tk := resolveExprKind(stmt.Rhs[0], imports, pkgEnv, localTypes, localStructType, modulePath)
				if tk != typeUnknown && len(stmt.Lhs) > 0 {
					if ident, ok := stmt.Lhs[0].(*ast.Ident); ok && ident.Name != "_" {
						localTypes[ident.Name] = tk
					}
				}
			}
		}
		return true
	})

	// Second pass: inspect selector expressions (catches both direct calls and function/method values) and calls.
	ast.Inspect(node, func(n ast.Node) bool {
		switch expr := n.(type) {
		case *ast.SelectorExpr:
			line := fset.Position(expr.Pos()).Line
			method := expr.Sel.Name

			// 1. Direct or function-value reference to sql.Open / sql.OpenDB / pgxpool.New (including aliased imports).
			if ident, isIdent := expr.X.(*ast.Ident); isIdent {
				if impPath, imported := imports[ident.Name]; imported && isRawDBOpenTarget(impPath, method) {
					if !reportedOpenPos[expr.Pos()] {
						reportedOpenPos[expr.Pos()] = true
						if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
							*out = append(*out, Violation{
								Rule:        "UOW_NO_RAW_DB_OPEN",
								File:        relSlash,
								Line:        line,
								Message:     fmt.Sprintf("direct %s.%s reference (%s) bypasses panGOlin resource lifecycle and UOW", ident.Name, method, impPath),
								Remediation: "inject persistence/database.Resource via DI and obtain executors with database.Current(ctx) inside uow.Within",
							})
						}
					}
					return true
				}
			}

			// 2. Receiver-typed .BeginTx / .Pool bypass check (ignores unrelated business types).
			if method == "BeginTx" || method == "Pool" {
				if _, isPkgIdent := expr.X.(*ast.Ident); isPkgIdent {
					if _, imported := imports[expr.X.(*ast.Ident).Name]; imported {
						return true // package selector like pgxpool.Pool (type name), not a method call
					}
				}
				recvKind := resolveExprKind(expr.X, imports, pkgEnv, localTypes, localStructType, modulePath)
				if recvKind == typeDBHandle && !reportedBypassPos[expr.Pos()] {
					reportedBypassPos[expr.Pos()] = true
					if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-raw-sql") {
						*out = append(*out, Violation{
							Rule:        "UOW_NO_BYPASS",
							File:        relSlash,
							Line:        line,
							Message:     fmt.Sprintf("direct .%s() on DB handle bypasses UnitOfWorkManager transaction and RLS guards", method),
							Remediation: "use UnitOfWorkManager.Within(ctx, opts, fn) and database.Current(ctx); if truly infrastructure-only, annotate with //archguard:allow-raw-sql reason=...",
						})
					}
				}
			}

		case *ast.CallExpr:
			sel, ok := expr.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			line := fset.Position(expr.Pos()).Line
			method := sel.Sel.Name

			// 3. Seed files must stay dialect-neutral and entity-first.
			if strings.Contains(strings.ToLower(relSlash), "seed") && isQueryMethod(method) {
				for _, arg := range expr.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					sqlText, err := strconv.Unquote(lit.Value)
					if err != nil {
						continue
					}
					lower := strings.ToLower(stripSQLComments(sqlText))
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

			// 4. Raw SQL targeting soft-deletable tables must contain an actual WHERE/ON predicate on softCol.
			if len(softTables) > 0 && isQueryMethod(method) {
				for _, arg := range expr.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					sqlText, err := strconv.Unquote(lit.Value)
					if err != nil {
						continue
					}
					cleaned := normalizeSQL(stripSQLComments(sqlText))
					if !(containsWord(cleaned, "select") || containsWord(cleaned, "update")) {
						continue
					}
					for _, tbl := range softTables {
						if sqlReferencesTable(cleaned, tbl) && !sqlHasSoftDeletePredicate(cleaned, softCol) {
							if !hasDirectiveNearLine(fset, file.Comments, line, "archguard:allow-soft-delete-escape") {
								*out = append(*out, Violation{
									Rule:        "DATAFILTER_SOFT_DELETE_ESCAPE",
									File:        relSlash,
									Line:        line,
									Message:     fmt.Sprintf("raw SQL against soft-deletable table %q lacks a WHERE/ON predicate on %q", tbl, softCol),
									Remediation: "use database.QuerySpec or persistence/bob ContextualSoftDeleteMod, or add an explicit //archguard:allow-soft-delete-escape reason=... comment",
								})
							}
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

// stripSQLComments removes /* ... */ block comments and -- ... line comments
// outside single-quoted string literals so comments cannot satisfy soft-delete checks.
func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	inSingle := false
	for i := 0; i < len(sql); i++ {
		if inSingle {
			b.WriteByte(sql[i])
			if sql[i] == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					i++
					b.WriteByte(sql[i])
				} else {
					inSingle = false
				}
			}
			continue
		}
		if sql[i] == '\'' {
			inSingle = true
			b.WriteByte(sql[i])
			continue
		}
		if sql[i] == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			i += 2
			for i+1 < len(sql) && !(sql[i] == '*' && sql[i+1] == '/') {
				i++
			}
			i++ // skip closing '/'
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(sql[i])
	}
	return b.String()
}

var multiSpaceRE = regexp.MustCompile(`\s+`)

func normalizeSQL(s string) string {
	return strings.ToLower(strings.TrimSpace(multiSpaceRE.ReplaceAllString(s, " ")))
}

func containsWord(lowerSQL, word string) bool {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(word) + `\b`)
	return re.FindStringIndex(lowerSQL) != nil
}

// sqlReferencesTable matches FROM/JOIN/UPDATE references to table, including
// optional quoting ("tbl", `tbl`) and optional schema qualification (app.tbl,
// "app"."tbl", `app`.`tbl`).
func sqlReferencesTable(cleanedLowerSQL, table string) bool {
	q := regexp.QuoteMeta(table)
	// Optional schema prefix: (?:(?:["`]?[a-z0-9_]+["`]?)\.)?
	pattern := `\b(?:from|join|update)\s+(?:(?:["` + "`" + `]?[a-z0-9_]+["` + "`" + `]?)\s*\.\s*)?["` + "`" + `]?` + q + `["` + "`" + `]?(?:\b|["` + "`" + `])`
	re := regexp.MustCompile(pattern)
	return re.FindStringIndex(cleanedLowerSQL) != nil
}

// sqlHasSoftDeletePredicate verifies that softCol appears inside a WHERE or
// JOIN ON predicate clause paired with a comparison / NULL check operator,
// rather than merely in a SELECT column projection list.
func sqlHasSoftDeletePredicate(cleanedLowerSQL, softCol string) bool {
	colQ := regexp.QuoteMeta(softCol)
	// Match optional alias/table prefix + optional quotes around softCol + predicate operator.
	predPattern := `(?:(?:["` + "`" + `]?[a-z0-9_]+["` + "`" + `]?)\s*\.\s*)?["` + "`" + `]?` + colQ + `["` + "`" + `]?\s+(?:is\s+null|is\s+not\s+null|=|!=|<>|<|>|<=|>=|\bin\b)`
	predRE := regexp.MustCompile(predPattern)

	// Extract everything from the first WHERE (or JOIN ... ON) onward so SELECT
	// projection columns before FROM/WHERE never satisfy the check.
	whereIdx := findKeywordIndex(cleanedLowerSQL, "where")
	onIdx := findKeywordIndex(cleanedLowerSQL, "on")
	start := -1
	if whereIdx >= 0 {
		start = whereIdx
	}
	if onIdx >= 0 && (start < 0 || onIdx < start) {
		start = onIdx
	}
	if start < 0 {
		return false
	}
	predicateRegion := cleanedLowerSQL[start:]
	return predRE.FindStringIndex(predicateRegion) != nil
}

func findKeywordIndex(s, kw string) int {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(kw) + `\b`)
	loc := re.FindStringIndex(s)
	if loc == nil {
		return -1
	}
	return loc[0]
}

func collectPackageStringConsts(files []parsedFile) map[string]string {
	consts := map[string]string{}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, name := range vs.Names {
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					if val, err := strconv.Unquote(lit.Value); err == nil {
						consts[name.Name] = val
					}
				}
			}
		}
	}
	return consts
}

func resolveStringArg(expr ast.Expr, pkgConsts map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.Ident:
		v, ok := pkgConsts[e.Name]
		return v, ok
	default:
		return "", false
	}
}

func checkUndefinedPermissions(
	fset *token.FileSet,
	pf parsedFile,
	pkgConsts map[string]string,
	modulePath string,
	defined map[string]struct{},
	out *[]Violation,
) {
	policyPkg := "security/policy"
	if modulePath != "" {
		policyPkg = modulePath + "/security/policy"
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var permExpr ast.Expr
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			switch fn.Sel.Name {
			case "Require":
				if ident, ok := fn.X.(*ast.Ident); ok {
					if imp, exists := pf.imports[ident.Name]; exists && (imp == policyPkg || strings.HasSuffix(imp, "/security/policy")) {
						if len(call.Args) >= 3 {
							permExpr = call.Args[2]
						}
					}
				}
			case "Authorize":
				// Authorizer.Authorize(ctx, permission) has 2 arguments.
				// ScopeProvider.Authorize(ctx, binding, permission) has 3 arguments.
				if len(call.Args) == 2 {
					permExpr = call.Args[1]
				} else if len(call.Args) == 3 {
					permExpr = call.Args[2]
				}
			case "RequirePermission":
				if len(call.Args) >= 1 {
					permExpr = call.Args[0]
				}
			}
		case *ast.Ident:
			if fn.Name == "RequirePermission" && len(call.Args) >= 1 {
				permExpr = call.Args[0]
			}
		}
		if permExpr == nil {
			return true
		}
		code, ok := resolveStringArg(permExpr, pkgConsts)
		if !ok || strings.TrimSpace(code) == "" {
			return true
		}
		if _, exists := defined[code]; exists {
			return true
		}
		line := fset.Position(call.Pos()).Line
		if hasDirectiveNearLine(fset, pf.file.Comments, line, "archguard:allow-dynamic-permission") {
			return true
		}
		*out = append(*out, Violation{
			Rule:        "PERMISSION_UNDEFINED",
			File:        pf.relSlash,
			Line:        line,
			Message:     fmt.Sprintf("permission code %q is not declared in policy.Registry", code),
			Remediation: "register the permission in a policy.DefinitionProvider, or annotate intentional dynamic checks with //archguard:allow-dynamic-permission reason=...",
		})
		return true
	})
}

func checkMissingI18nKeys(
	fset *token.FileSet,
	pf parsedFile,
	pkgConsts map[string]string,
	defined map[string]struct{},
	out *[]Violation,
) {
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 3 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Localize" && sel.Sel.Name != "T") {
			return true
		}
		res, ok1 := resolveStringArg(call.Args[1], pkgConsts)
		key, ok2 := resolveStringArg(call.Args[2], pkgConsts)
		if !ok1 || !ok2 || strings.TrimSpace(res) == "" || strings.TrimSpace(key) == "" {
			return true
		}
		full := res + ":" + key
		if _, exists := defined[full]; exists {
			return true
		}
		line := fset.Position(call.Pos()).Line
		if hasDirectiveNearLine(fset, pf.file.Comments, line, "archguard:allow-dynamic-i18n") {
			return true
		}
		*out = append(*out, Violation{
			Rule:        "I18N_KEY_MISSING",
			File:        pf.relSlash,
			Line:        line,
			Message:     fmt.Sprintf("localization key %q is not defined in i18n resources", full),
			Remediation: "add the key to the resource's VFS JSON bundle, or annotate intentional dynamic keys with //archguard:allow-dynamic-i18n reason=...",
		})
		return true
	})
}

type discoveredModule struct {
	root              string // e.g. "modules"
	name              string // e.g. "orders"
	relDir            string // e.g. "modules/orders"
	sampleFile        string
	hasMeta           bool
	metaFile          string
	metaLine          int
	metaType          string // receiver type name implementing ModuleMetadata (e.g. "Module")
	allowUnregistered bool   // //archguard:allow-unregistered-module reason=... next to ModuleMetadata
}

func checkModuleContracts(
	fset *token.FileSet,
	byDir map[string][]parsedFile,
	dirOrder []string,
	modulePath string,
	modRoots []string,
	out *[]Violation,
) {
	cleanRoots := make([]string, 0, len(modRoots))
	for _, r := range modRoots {
		trimmed := strings.Trim(filepath.ToSlash(strings.TrimSpace(r)), "/")
		if trimmed != "" {
			cleanRoots = append(cleanRoots, trimmed)
		}
	}
	if len(cleanRoots) == 0 {
		return
	}

	modOrder := make([]string, 0)
	mods := map[string]*discoveredModule{}

	for _, dirKey := range dirOrder {
		root, name, ok := matchModuleDir(dirKey, cleanRoots)
		if !ok {
			continue
		}
		relDir := root + "/" + name
		dm, exists := mods[relDir]
		if !exists {
			sample := relDir
			if len(byDir[dirKey]) > 0 {
				sample = byDir[dirKey][0].relSlash
			}
			dm = &discoveredModule{
				root:       root,
				name:       name,
				relDir:     relDir,
				sampleFile: sample,
			}
			mods[relDir] = dm
			modOrder = append(modOrder, relDir)
		}
		// Inspect the module root package itself for ModuleMetadata() and Export().
		if dirKey == relDir {
			for _, pf := range byDir[dirKey] {
				if line, typeName, found := findModuleMetadataMethod(fset, pf.file); found {
					dm.hasMeta = true
					dm.metaFile = pf.relSlash
					dm.metaLine = line
					dm.metaType = typeName
					if hasDirectiveNearLine(fset, pf.file.Comments, line, "archguard:allow-unregistered-module") {
						dm.allowUnregistered = true
					}
				}
				checkModulePrivatePortExports(fset, pf, name, relDir, modulePath, out)
			}
		}
	}

	// Build set of module relDirs wired via module.Of[...] or StartRoot outside their own package.
	registered := map[string]bool{}
	for _, dirKey := range dirOrder {
		for _, pf := range byDir[dirKey] {
			srcRoot, srcMod, srcInMod := matchModuleDir(dirKey, cleanRoots)
			srcRelDir := ""
			if srcInMod {
				srcRelDir = srcRoot + "/" + srcMod
			}

			// 1. Detect module.Of[alias.Type]() / StartRoot wiring referencing another module.
			collectWiredModules(pf, srcRelDir, modulePath, mods, registered)

			// 2. Enforce MODULE_PRIVATE_IMPORT across module boundaries.
			for _, spec := range pf.file.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil || imp == "" {
					continue
				}
				tgtRelDir, subpkg, ok := resolveImportedModule(imp, modulePath, cleanRoots)
				if !ok || subpkg == "" {
					continue
				}
				// Importing own subpackages inside the same module is allowed.
				if srcRelDir == tgtRelDir {
					continue
				}
				// Public contracts subpackage is explicitly allowed for cross-module use.
				if subpkg == "contracts" || strings.HasPrefix(subpkg, "contracts/") {
					continue
				}
				line := fset.Position(spec.Pos()).Line
				// Sibling modules may never import another module's internal/domain/application/infrastructure packages.
				if srcInMod {
					*out = append(*out, Violation{
						Rule:        "MODULE_PRIVATE_IMPORT",
						File:        pf.relSlash,
						Line:        line,
						Message:     fmt.Sprintf("module %q imports private subpackage %q of module %q", srcRelDir, imp, tgtRelDir),
						Remediation: fmt.Sprintf("depend on %q via DependsOn() + module.Of[...] and import only %q/contracts or exported service interfaces", tgtRelDir, tgtRelDir),
					})
					continue
				}
				// Even outside modules/ (e.g. internal/app or cmd), never directly import a module's persistence/infrastructure adapter.
				firstSub := strings.SplitN(subpkg, "/", 2)[0]
				if firstSub == "infrastructure" || firstSub == "database" || firstSub == "internal" {
					*out = append(*out, Violation{
						Rule:        "MODULE_PRIVATE_IMPORT",
						File:        pf.relSlash,
						Line:        line,
						Message:     fmt.Sprintf("external package imports private persistence/internal subpackage %q of module %q", imp, tgtRelDir),
						Remediation: fmt.Sprintf("wire adapters inside %s/module.go (Configure) and resolve only exported services through DI", tgtRelDir),
					})
				}
			}
		}
	}

	// Emit MODULE_CONTRACT_MISSING or MODULE_UNREGISTERED in deterministic order.
	for _, relDir := range modOrder {
		dm := mods[relDir]
		if !dm.hasMeta {
			*out = append(*out, Violation{
				Rule:        "MODULE_CONTRACT_MISSING",
				File:        dm.sampleFile,
				Line:        1,
				Message:     fmt.Sprintf("directory %q contains Go code but defines no type implementing ModuleMetadata() module.Metadata", dm.relDir),
				Remediation: fmt.Sprintf("run 'pangolin module add %s --preset service' or define type Module struct{} in %s/module.go implementing ModuleMetadata() module.Metadata, DependsOn() []module.Ref, and Configure(b module.RootBuilder) error", dm.name, dm.relDir),
			})
			continue
		}
		if !registered[relDir] && !dm.allowUnregistered {
			*out = append(*out, Violation{
				Rule:        "MODULE_UNREGISTERED",
				File:        dm.metaFile,
				Line:        dm.metaLine,
				Message:     fmt.Sprintf("module %q defines ModuleMetadata() but is never registered via module.Of[...] or instantiated as a root module (&%s.%s{}) outside its own package", dm.relDir, dm.name, dm.metaType),
				Remediation: fmt.Sprintf("add module.Of[%s.%s]() to modules/registry.go (UserRoot.DependsOn) or a root module DependsOn(); for intentionally optional/conditional modules annotate ModuleMetadata with //archguard:allow-unregistered-module reason=...", dm.name, dm.metaType),
			})
		}
	}
}

func matchModuleDir(dirKey string, cleanRoots []string) (root, name string, ok bool) {
	for _, r := range cleanRoots {
		prefix := r + "/"
		if !strings.HasPrefix(dirKey, prefix) {
			continue
		}
		rest := strings.TrimPrefix(dirKey, prefix)
		if rest == "" {
			continue
		}
		seg := strings.SplitN(rest, "/", 2)[0]
		if seg == "" || seg == "." {
			continue
		}
		return r, seg, true
	}
	return "", "", false
}

func resolveImportedModule(imp, modulePath string, cleanRoots []string) (relDir, subpkg string, ok bool) {
	trimmed := imp
	if modulePath != "" {
		if !strings.HasPrefix(imp, modulePath+"/") {
			return "", "", false
		}
		trimmed = strings.TrimPrefix(imp, modulePath+"/")
	}
	for _, r := range cleanRoots {
		prefix := r + "/"
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		rest := strings.TrimPrefix(trimmed, prefix)
		parts := strings.SplitN(rest, "/", 2)
		if parts[0] == "" {
			continue
		}
		sub := ""
		if len(parts) == 2 {
			sub = parts[1]
		}
		return r + "/" + parts[0], sub, true
	}
	return "", "", false
}

func findModuleMetadataMethod(fset *token.FileSet, file *ast.File) (int, string, bool) {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 || fn.Name == nil || fn.Name.Name != "ModuleMetadata" {
			continue
		}
		if fn.Type == nil || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
			continue
		}
		if fn.Type.Params != nil && len(fn.Type.Params.List) != 0 {
			continue
		}
		matched := false
		switch rt := fn.Type.Results.List[0].Type.(type) {
		case *ast.SelectorExpr:
			matched = rt.Sel != nil && rt.Sel.Name == "Metadata"
		case *ast.Ident:
			matched = rt.Name == "Metadata"
		}
		if !matched {
			continue
		}
		recv := fn.Recv.List[0].Type
		if star, ok := recv.(*ast.StarExpr); ok {
			recv = star.X
		}
		typeName := "Module"
		if ident, ok := recv.(*ast.Ident); ok {
			typeName = ident.Name
		}
		return fset.Position(fn.Pos()).Line, typeName, true
	}
	return 0, "", false
}

func collectWiredModules(
	pf parsedFile,
	srcRelDir string,
	modulePath string,
	mods map[string]*discoveredModule,
	registered map[string]bool,
) {
	aliasToMod := map[string]string{}
	for alias, imp := range pf.imports {
		for relDir := range mods {
			if relDir == srcRelDir {
				continue
			}
			want := relDir
			if modulePath != "" {
				want = modulePath + "/" + relDir
			}
			if imp == want || (modulePath == "" && strings.HasSuffix(imp, "/"+relDir)) {
				aliasToMod[alias] = relDir
			}
		}
	}
	if len(aliasToMod) == 0 {
		return
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CompositeLit:
			// Root instantiation anywhere outside the module package:
			// &alias.Module{} handed to StartRoot, returned from ForRoot, or
			// collected in a []any root slice.
			if s, ok := node.Type.(*ast.SelectorExpr); ok {
				if ident, ok := s.X.(*ast.Ident); ok {
					if relDir, found := aliasToMod[ident.Name]; found && s.Sel.Name == mods[relDir].metaType {
						registered[relDir] = true
					}
				}
			}
		case *ast.CallExpr:
			// module.Of[alias.Module]() typed dependency edge.
			if idx, ok := node.Fun.(*ast.IndexExpr); ok {
				if sel, ok := idx.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Of" {
					if argSel, ok := idx.Index.(*ast.SelectorExpr); ok {
						if ident, ok := argSel.X.(*ast.Ident); ok {
							if relDir, found := aliasToMod[ident.Name]; found {
								registered[relDir] = true
							}
						}
					}
				}
			}
			// runtime.StartRoot(..., alias.New()) style root constructors.
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "StartRoot" {
				for _, arg := range node.Args {
					ast.Inspect(arg, func(inner ast.Node) bool {
						if s, ok := inner.(*ast.SelectorExpr); ok {
							if ident, ok := s.X.(*ast.Ident); ok {
								if relDir, found := aliasToMod[ident.Name]; found {
									registered[relDir] = true
								}
							}
						}
						return true
					})
				}
			}
		}
		return true
	})
}

// privateAdapterSubpackages are module subpackages whose types are adapters
// and must never cross the module boundary through Export(...).
var privateAdapterSubpackages = map[string]bool{"infrastructure": true, "database": true, "internal": true}

func checkModulePrivatePortExports(fset *token.FileSet, pf parsedFile, modName, modRelDir, modulePath string, out *[]Violation) {
	modImport := modRelDir
	if modulePath != "" {
		modImport = modulePath + "/" + modRelDir
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Export" {
			return true
		}
		for _, arg := range call.Args {
			qualifier, typeName := extractExportedType(arg)
			if typeName == "" {
				continue
			}
			subpkg := ""
			if qualifier != "" {
				imp := pf.imports[qualifier]
				switch {
				case strings.HasPrefix(imp, modImport+"/"):
					subpkg = strings.TrimPrefix(imp, modImport+"/")
				case modulePath == "" && strings.Contains(imp, "/"+modRelDir+"/"):
					subpkg = imp[strings.Index(imp, "/"+modRelDir+"/")+len(modRelDir)+2:]
				}
			}
			firstSub := strings.SplitN(subpkg, "/", 2)[0]
			if firstSub == "contracts" {
				// Public contract types (e.g. contracts.ObjectStore) are always exportable.
				continue
			}
			reason := ""
			lower := strings.ToLower(typeName)
			switch {
			case privateAdapterSubpackages[firstSub]:
				reason = fmt.Sprintf("adapter type %s.%s from private subpackage %q", qualifier, typeName, firstSub)
			case strings.HasSuffix(lower, "repository") || strings.HasSuffix(lower, "dao"):
				reason = fmt.Sprintf("persistence port %q", typeName)
			}
			if reason == "" {
				continue
			}
			*out = append(*out, Violation{
				Rule:        "MODULE_PRIVATE_PORT_EXPORT",
				File:        pf.relSlash,
				Line:        fset.Position(arg.Pos()).Line,
				Message:     fmt.Sprintf("module %q exports %s", modName, reason),
				Remediation: "keep infrastructure/database adapters and *Repository/*DAO ports module-private; Export only application services, query ports, or types declared in the module's contracts/ package",
			})
		}
		return true
	})
}

func extractExportedType(expr ast.Expr) (qualifier, name string) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", ""
	}
	idx, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return "", ""
	}
	t := idx.Index
	for {
		star, ok := t.(*ast.StarExpr)
		if !ok {
			break
		}
		t = star.X
	}
	switch v := t.(type) {
	case *ast.SelectorExpr:
		if ident, ok := v.X.(*ast.Ident); ok {
			return ident.Name, v.Sel.Name
		}
		return "", v.Sel.Name
	case *ast.Ident:
		return "", v.Name
	default:
		return "", ""
	}
}
