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
	// VOExports optionally supplies the Go export file index for value object checks.
	VOExports string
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
	// permitted to call sql.Open / Begin / BeginTx / Pool (for example "cmd",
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
	// EnforceClockDiscipline statically blocks direct wall-clock and timer
	// bypasses (time.Now/Since/Until/Sleep/NewTimer/NewTicker/After/AfterFunc,
	// inline clock.System() outside composition roots, clock.Effective(nil),
	// and SQL DML wall-clock expressions like NOW()/CURRENT_TIMESTAMP/datetime('now')).
	EnforceClockDiscipline bool
	// AllowWallClockDirs lists relative path prefixes exempt from direct time.*
	// and SQL wall-clock checks when EnforceClockDiscipline is true.
	// "kernel/clock" is always exempt.
	AllowWallClockDirs []string
	// AllowSystemClockDirs lists composition-root path prefixes permitted to
	// wire clock.System() directly. Defaults to DefaultAllowSystemClockDirs().
	AllowSystemClockDirs []string
	// EnforceTestClockDiscipline scans *_test.go files for raw wall-clock waits
	// (time.Sleep) unless annotated with //archguard:allow-test-wait reason=...
	EnforceTestClockDiscipline bool
	// EnforceAppArchitecture enables application-level AI iron-cage rules:
	// APP_NO_SHADOW_PACKAGES, APP_ENTRYPOINT_INTEGRITY,
	// HTTP_NO_UNBOUNDED_MUX_OR_SERVE, GOMOD_NO_COMPETING_STACK,
	// AUTHZ_NO_RBAC_BYPASS, and AUTHZ_ENDPOINT_REQUIRES_POLICY.
	EnforceAppArchitecture bool
	// AllowedAppDirs lists top-level/prefix directories allowed when
	// EnforceAppArchitecture is true. Defaults to DefaultAllowedAppDirs().
	AllowedAppDirs []string
	// AllowedExternalModules permits specific go.mod module prefixes otherwise
	// blocked by GOMOD_NO_COMPETING_STACK.
	AllowedExternalModules []string
	// EnforceZeroEscapeBudget locks unapproved //archguard:allow-* directives to 0.
	EnforceZeroEscapeBudget bool
	// MaxEscapeDirectives caps unapproved //archguard:allow-* directives when
	// EnforceZeroEscapeBudget is false.
	MaxEscapeDirectives int
	// AllowedDirectives maps slash-normalized relative file paths to approved
	// //archguard:allow-* directive tokens excluded from DIRECTIVE_BUDGET_LOCK.
	AllowedDirectives map[string][]string
	// AuthzControlPlaneDirs lists path prefixes exempt from AUTHZ_NO_RBAC_BYPASS
	// (defaults to DefaultAuthzControlPlaneDirs()).
	AuthzControlPlaneDirs []string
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
	modulePath := strings.TrimSpace(cfg.ModulePath)
	if modulePath == "" {
		modulePath = readModulePathFromGoMod(cfg.RootDir)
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
		"artifacts":    {},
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
	var testFiles []parsedFile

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
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		isTestFile := strings.HasSuffix(d.Name(), "_test.go")
		needTests := cfg.EnforceTestClockDiscipline || cfg.EnforceZeroEscapeBudget || cfg.MaxEscapeDirectives > 0 || len(cfg.AllowedDirectives) > 0
		if isTestFile && !needTests {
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
		if isTestFile {
			testFiles = append(testFiles, parsedFile{
				relSlash: relSlash,
				dir:      dirKey,
				file:     file,
			})
			return nil
		}
		if _, exists := byDir[dirKey]; !exists {
			dirOrder = append(dirOrder, dirKey)
		}
		byDir[dirKey] = append(byDir[dirKey], parsedFile{
			relSlash: relSlash,
			dir:      dirKey,
			file:     file,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Build map of local directory -> actual declared Go package name so unaliased
	// imports of local packages whose package name differs from their directory name
	// resolve accurately across all rules.
	localPkgNames := map[string]string{}
	for _, dirKey := range dirOrder {
		if files := byDir[dirKey]; len(files) > 0 && files[0].file.Name != nil {
			localPkgNames[dirKey] = files[0].file.Name.Name
		}
	}
	for _, dirKey := range dirOrder {
		files := byDir[dirKey]
		for i := range files {
			files[i].imports = buildImportMap(files[i].file, modulePath, localPkgNames)
		}
		byDir[dirKey] = files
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

	allowSysClock := cfg.AllowSystemClockDirs
	if len(allowSysClock) == 0 {
		allowSysClock = DefaultAllowSystemClockDirs()
	}

	for _, dirKey := range dirOrder {
		files := byDir[dirKey]
		if cfg.VOExports != "" || declaresValueObject(files) {
			if e := checkVO(fset, files, path.Join(modulePath, dirKey), filepath.Join(cfg.RootDir, dirKey), cfg.VOExports, &violations); e != nil {
				return nil, e
			}
		}
		pkgTypes := collectPackageTypeEnv(files, modulePath)
		pkgConsts := collectPackageStringConsts(files)
		for _, pf := range files {
			checkImports(fset, pf.file, pf.relSlash, modulePath, &violations)
			if !isUnderAnyPrefix(pf.relSlash, allowRaw) {
				checkRawDBAndSQL(fset, pf, pkgTypes, modulePath, softTables, softCol, &violations)
			}
			if len(definedPerms) > 0 {
				checkUndefinedPermissions(fset, pf, pkgConsts, modulePath, definedPerms, &violations)
			}
			if len(definedI18n) > 0 {
				checkMissingI18nKeys(fset, pf, pkgConsts, definedI18n, &violations)
			}
			if cfg.EnforceClockDiscipline {
				checkClockDiscipline(fset, pf, modulePath, cfg.AllowWallClockDirs, allowSysClock, &violations)
			}
		}
	}
	if cfg.EnforceTestClockDiscipline {
		for i := range testFiles {
			testFiles[i].imports = buildImportMap(testFiles[i].file, modulePath, localPkgNames)
			checkTestClockDiscipline(fset, testFiles[i], modulePath, &violations)
		}
	}
	if cfg.EnforceModuleContracts {
		modRoots := cfg.ModuleRootDirs
		if len(modRoots) == 0 {
			modRoots = []string{"modules"}
		}
		checkModuleContracts(fset, byDir, dirOrder, modulePath, modRoots, &violations)
	}
	if cfg.EnforceAppArchitecture {
		checkAppArchitecture(fset, cfg, byDir, dirOrder, modulePath, &violations)
	}
	if cfg.EnforceZeroEscapeBudget || cfg.MaxEscapeDirectives > 0 || len(cfg.AllowedDirectives) > 0 {
		checkDirectiveBudget(fset, cfg, byDir, dirOrder, testFiles, &violations)
	}
	return violations, nil
}

func readModulePathFromGoMod(rootDir string) string {
	data, err := os.ReadFile(filepath.Join(rootDir, "go.mod"))
	if err != nil {
		return ""
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "module\t") {
			rest := strings.TrimSpace(line[len("module"):])
			if unquoted, err := strconv.Unquote(rest); err == nil {
				return strings.TrimSpace(unquoted)
			}
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return ""
}

func buildImportMap(file *ast.File, modulePath string, localPkgNames map[string]string) map[string]string {
	m := map[string]string{}
	prefix := strings.TrimSuffix(modulePath, "/")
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
		localName := ""
		if prefix != "" && len(localPkgNames) > 0 {
			if impPath == prefix {
				localName = localPkgNames["."]
			} else if strings.HasPrefix(impPath, prefix+"/") {
				localName = localPkgNames[strings.TrimPrefix(impPath, prefix+"/")]
			}
		}
		if localName == "" {
			localName = defaultImportLocalName(impPath)
		}
		m[localName] = impPath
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
