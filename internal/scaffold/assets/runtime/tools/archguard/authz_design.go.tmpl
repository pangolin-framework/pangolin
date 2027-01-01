package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// RuleAuthzCustomScopeAuthorizeAdvisory is a non-blocking advisory warning
// encouraging teams and AI agents to route dynamic authorization through
// security/scope/external + policy.RoleResolver + RoleTemplateStore +
// *policy.GrantAuthorizer rather than hardcoding rules in ScopeProvider.Authorize.
const RuleAuthzCustomScopeAuthorizeAdvisory = "AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY"

// AuthzDesignWarning describes one non-blocking authorization design advisory.
type AuthzDesignWarning struct {
	Rule           string `json:"rule"`
	File           string `json:"file"`
	Line           int    `json:"line"`
	Message        string `json:"message"`
	Recommendation string `json:"recommendation"`
}

func (w AuthzDesignWarning) String() string {
	return fmt.Sprintf("[ADVISORY][%s] %s:%d: %s (Hint: %s)", w.Rule, w.File, w.Line, w.Message, w.Recommendation)
}

// AuthzDesignConfig configures CheckAuthzDesign.
type AuthzDesignConfig struct {
	RootDir    string
	ModulePath string
	SkipDirs   []string
	// ScanDirs defaults to ["modules"].
	ScanDirs []string
}

// AuthzDesignReport collects advisory authorization design warnings without
// modifying files or failing archguard.Check.
type AuthzDesignReport struct {
	Warnings []AuthzDesignWarning `json:"warnings"`
}

// CheckAuthzDesign inspects module Go source files for custom hardcoded
// ScopeProvider.Authorize implementations, hierarchy.ProviderConfig.AuthorizeFunc,
// and external.ProviderConfig.CustomAuthorizeEscapeHatch. Warnings are advisory
// diagnostics (never fed into archguard.Check or DIRECTIVE_BUDGET_LOCK) so
// lower-capability AI agents never get trapped in retry loops.
func CheckAuthzDesign(cfg AuthzDesignConfig) (AuthzDesignReport, error) {
	if strings.TrimSpace(cfg.RootDir) == "" {
		return AuthzDesignReport{}, fmt.Errorf("archguard: RootDir is required")
	}
	rootAbs, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return AuthzDesignReport{}, err
	}
	modulePath := strings.TrimSpace(cfg.ModulePath)
	if modulePath == "" {
		modulePath = readModulePathFromGoMod(rootAbs)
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
	scanDirs := cfg.ScanDirs
	if len(scanDirs) == 0 {
		scanDirs = []string{"modules"}
	}

	fset := token.NewFileSet()
	var report AuthzDesignReport
	err = filepath.WalkDir(rootAbs, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if _, skip := skipDirSet[d.Name()]; skip {
				return filepath.SkipDir
			}
			if filePath != rootAbs {
				if _, err := os.Stat(filepath.Join(filePath, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(rootAbs, filePath)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if !isUnderAnyPrefix(relSlash, scanDirs) {
			return nil
		}
		file, err := parser.ParseFile(fset, filePath, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("archguard parse %s: %w", relSlash, err)
		}
		imports := buildImportMap(file, modulePath, nil)
		inspectAuthzDesignFile(fset, relSlash, file, imports, &report.Warnings)
		return nil
	})
	if err != nil {
		return AuthzDesignReport{}, err
	}
	return report, nil
}

func inspectAuthzDesignFile(fset *token.FileSet, relSlash string, file *ast.File, imports map[string]string, out *[]AuthzDesignWarning) {
	const rec = "prefer security/scope/external with FetchAuthority + policy.RoleResolver + RoleTemplateStore + *policy.GrantAuthorizer (run: pangolin module add <name> --preset scope --kind <kind> --parent tenant --authority external)"

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name == nil || fn.Name.Name != "Authorize" || fn.Body == nil {
			continue
		}
		if !isScopeProviderAuthorizeSig(fn.Type, imports) {
			continue
		}
		if delegatesToPolicy(fn.Body) {
			continue
		}
		*out = append(*out, AuthzDesignWarning{
			Rule:           RuleAuthzCustomScopeAuthorizeAdvisory,
			File:           relSlash,
			Line:           fset.Position(fn.Name.Pos()).Line,
			Message:        "custom ScopeProvider.Authorize does not appear to delegate to policy.Authorizer/PrincipalAuthorizer",
			Recommendation: rec,
		})
	}

	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "ProviderConfig" {
			return true
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		imp := imports[pkgIdent.Name]
		isHierarchy := strings.HasSuffix(imp, "/security/scope/hierarchy")
		isExternal := strings.HasSuffix(imp, "/security/scope/external")
		if !isHierarchy && !isExternal {
			return true
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			if isNilIdent(kv.Value) {
				continue
			}
			if isHierarchy && key.Name == "AuthorizeFunc" {
				*out = append(*out, AuthzDesignWarning{
					Rule:           RuleAuthzCustomScopeAuthorizeAdvisory,
					File:           relSlash,
					Line:           fset.Position(key.Pos()).Line,
					Message:        "hierarchy.ProviderConfig.AuthorizeFunc bypasses *policy.GrantAuthorizer when not strictly needed",
					Recommendation: rec,
				})
			}
			if isExternal && key.Name == "CustomAuthorizeEscapeHatch" {
				*out = append(*out, AuthzDesignWarning{
					Rule:           RuleAuthzCustomScopeAuthorizeAdvisory,
					File:           relSlash,
					Line:           fset.Position(key.Pos()).Line,
					Message:        "external.ProviderConfig.CustomAuthorizeEscapeHatch is a last-resort override; confirm policy.RoleResolver/RuleEvaluator cannot express this rule",
					Recommendation: rec,
				})
			}
		}
		return true
	})
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

func isScopeProviderAuthorizeSig(ft *ast.FuncType, imports map[string]string) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	var paramTypes []ast.Expr
	for _, field := range ft.Params.List {
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			paramTypes = append(paramTypes, field.Type)
		}
	}
	if len(paramTypes) != 3 {
		return false
	}
	sel, ok := paramTypes[1].(*ast.SelectorExpr)
	if !ok || sel.Sel == nil || sel.Sel.Name != "ScopeBinding" {
		return false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return strings.HasSuffix(imports[pkgIdent.Name], "/security/scope")
}

func delegatesToPolicy(body *ast.BlockStmt) bool {
	delegates := false
	ast.Inspect(body, func(n ast.Node) bool {
		if delegates {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil {
			switch sel.Sel.Name {
			case "Authorize", "AuthorizePrincipal", "Require":
				delegates = true
			}
		}
		return true
	})
	return delegates
}
