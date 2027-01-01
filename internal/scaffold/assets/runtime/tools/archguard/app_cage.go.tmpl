package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultAllowedAppDirs returns the approved directory skeleton for generated
// panGOlin applications when EnforceAppArchitecture is enabled.
func DefaultAllowedAppDirs() []string {
	return []string{
		"cmd",
		"foundation",
		"internal/app",
		"internal/devidp",
		"contracts",
		"modules",
	}
}

// DefaultAuthzControlPlaneDirs returns path prefixes permitted to inspect role
// names directly for permission/role administration.
func DefaultAuthzControlPlaneDirs() []string {
	return []string{
		"foundation",
		"security/policy",
		"modules/organization",
	}
}

var competingStackPrefixes = []string{
	"gorm.io/",
	"github.com/jmoiron/sqlx",
	"github.com/gin-gonic/gin",
	"github.com/labstack/echo",
	"github.com/gofiber/fiber",
	"github.com/go-chi/chi",
	"github.com/spf13/viper",
	"github.com/robfig/cron",
}

var forbiddenRBACNames = map[string]bool{
	"IsAdmin":      true,
	"IsSuperAdmin": true,
	"IsRoot":       true,
	"HasRole":      true,
	"RequireRole":  true,
	"isAdmin":      true,
	"isSuperAdmin": true,
	"isRoot":       true,
	"hasRole":      true,
	"requireRole":  true,
}

var forbiddenRoleLiterals = map[string]bool{
	"admin":       true,
	"superadmin":  true,
	"super_admin": true,
	"root":        true,
	"owner":       true,
}

var forbiddenHTTPServeSymbols = map[string]bool{
	"ListenAndServe":    true,
	"ListenAndServeTLS": true,
	"Serve":             true,
	"DefaultServeMux":   true,
	"Handle":            true,
	"HandleFunc":        true,
}

var endpointConstructors = map[string]bool{
	"CommandEndpoint":        true,
	"QueryEndpoint":          true,
	"TypedQueryEndpoint":     true,
	"HTMLCommandEndpoint":    true,
	"HTMLQueryEndpoint":      true,
	"SSEEndpoint":            true,
	"StreamUploadEndpoint":   true,
	"StreamDownloadEndpoint": true,
}

var policyOptionNames = map[string]bool{
	"WithPermission":  true,
	"WithPublicEntry": true,
	"WithEntry":       true,
}

var reDirectiveToken = regexp.MustCompile(`archguard:allow-[a-z0-9-]+`)

func checkAppArchitecture(
	fset *token.FileSet,
	cfg Config,
	byDir map[string][]parsedFile,
	dirOrder []string,
	_ string,
	out *[]Violation,
) {
	allowedDirs := cfg.AllowedAppDirs
	if len(allowedDirs) == 0 {
		allowedDirs = DefaultAllowedAppDirs()
	}
	controlPlane := cfg.AuthzControlPlaneDirs
	if len(controlPlane) == 0 {
		controlPlane = DefaultAuthzControlPlaneDirs()
	}
	httpExempt := []string{"internal/app", "internal/devidp", "cmd/devidp", "transport/http"}
	rbacExempt := append(append([]string(nil), controlPlane...), "internal/app", "internal/devidp", "cmd")

	checkGoModCompetingStack(cfg.RootDir, cfg.AllowedExternalModules, out)

	for _, dirKey := range dirOrder {
		files := byDir[dirKey]
		if len(files) == 0 {
			continue
		}
		if dirKey != "." && !isUnderAnyPrefix(dirKey, allowedDirs) {
			*out = append(*out, Violation{
				Rule:        "APP_NO_SHADOW_PACKAGES",
				File:        files[0].relSlash,
				Line:        1,
				Message:     fmt.Sprintf("package directory %q is outside approved panGOlin application layout", dirKey),
				Remediation: "run `pangolin module add <name> --preset crud` to place business code under modules/<name>/ and register it in modules/registry.go",
			})
		}
		for _, pf := range files {
			if isUnderAnyPrefix(pf.relSlash, []string{"cmd"}) {
				checkEntrypointIntegrity(fset, pf, out)
			}
			if !isUnderAnyPrefix(pf.relSlash, httpExempt) {
				checkUnboundedHTTP(fset, pf, out)
			}
			if !isUnderAnyPrefix(pf.relSlash, rbacExempt) {
				checkRBACBypass(fset, pf, out)
			}
			checkEndpointRequiresPolicy(fset, pf, out)
		}
	}
}

func checkEntrypointIntegrity(fset *token.FileSet, pf parsedFile, out *[]Violation) {
	for _, spec := range pf.file.Imports {
		imp := strings.Trim(spec.Path.Value, `"`)
		if imp == "database/sql" || imp == "github.com/jackc/pgx/v5" || imp == "github.com/jackc/pgx/v5/pgxpool" {
			*out = append(*out, Violation{
				Rule:        "APP_ENTRYPOINT_INTEGRITY",
				File:        pf.relSlash,
				Line:        fset.Position(spec.Pos()).Line,
				Message:     fmt.Sprintf("cmd entrypoint imports database driver package %q directly", imp),
				Remediation: "keep cmd/*/main.go as a pure signal/startup shell; move database access to modules/<name>/infrastructure using uow and database.Current(ctx)",
			})
		}
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				imp := pf.imports[id.Name]
				if (imp == "database/sql" && sel.Sel.Name == "Open") ||
					(imp == "github.com/jackc/pgx/v5/pgxpool" && sel.Sel.Name == "New") {
					*out = append(*out, Violation{
						Rule:        "APP_ENTRYPOINT_INTEGRITY",
						File:        pf.relSlash,
						Line:        fset.Position(call.Pos()).Line,
						Message:     fmt.Sprintf("cmd entrypoint calls %s.%s directly", id.Name, sel.Sel.Name),
						Remediation: "keep cmd/*/main.go as a pure app.Run(ctx) shell",
					})
				}
			}
		}
		return true
	})
	if pf.relSlash == "cmd/api/main.go" {
		hasControlledStart := false
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "main" || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				imp := pf.imports[id.Name]
				if (sel.Sel.Name == "Run" && strings.HasSuffix(imp, "/internal/app")) ||
					((sel.Sel.Name == "Run") && strings.HasSuffix(imp, "/kernel/app")) ||
					((sel.Sel.Name == "StartRoot" || sel.Sel.Name == "Start") && strings.HasSuffix(imp, "/kernel/runtime")) {
					hasControlledStart = true
				}
				return true
			})
		}
		if !hasControlledStart {
			*out = append(*out, Violation{
				Rule:        "APP_ENTRYPOINT_INTEGRITY",
				File:        pf.relSlash,
				Line:        1,
				Message:     "cmd/api/main.go does not invoke a controlled startup entrypoint (app.Run or runtime.StartRoot)",
				Remediation: "delegate startup to internal/app.Run(ctx) or kernel/runtime.StartRoot(ctx, host, ...)",
			})
		}
	}
}

func checkUnboundedHTTP(fset *token.FileSet, pf parsedFile, out *[]Violation) {
	httpAliases := map[string]bool{}
	for alias, imp := range pf.imports {
		if imp == "net/http" {
			httpAliases[alias] = true
		}
	}
	if len(httpAliases) == 0 {
		return
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || !httpAliases[id.Name] || !forbiddenHTTPServeSymbols[sel.Sel.Name] {
			return true
		}
		*out = append(*out, Violation{
			Rule:        "HTTP_NO_UNBOUNDED_MUX_OR_SERVE",
			File:        pf.relSlash,
			Line:        fset.Position(sel.Pos()).Line,
			Message:     fmt.Sprintf("direct net/http.%s bypasses panGOlin managed server and endpoint pipeline", sel.Sel.Name),
			Remediation: "build protected handlers via transport/http (CommandEndpoint, QueryEndpoint, SSEEndpoint, mvc, pages) and mount them through the managed host router",
		})
		return true
	})
}

func checkGoModCompetingStack(rootDir string, allowed []string, out *[]Violation) {
	raw, err := os.ReadFile(filepath.Join(rootDir, "go.mod"))
	if err != nil {
		return
	}
	inRequire := false
	for i, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "require (") || line == "require(" {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			inRequire = false
			continue
		}
		modLine := ""
		if inRequire {
			modLine = line
		} else if strings.HasPrefix(line, "require ") || strings.HasPrefix(line, "require\t") {
			modLine = strings.TrimSpace(line[len("require"):])
		}
		if modLine == "" {
			continue
		}
		fields := strings.Fields(modLine)
		if len(fields) == 0 {
			continue
		}
		modPath := strings.Trim(fields[0], `"`)
		if matchesAnyPrefix(modPath, allowed) {
			continue
		}
		if matchesAnyPrefix(modPath, competingStackPrefixes) {
			*out = append(*out, Violation{
				Rule:        "GOMOD_NO_COMPETING_STACK",
				File:        "go.mod",
				Line:        i + 1,
				Message:     fmt.Sprintf("go.mod requires competing framework/stack %q", modPath),
				Remediation: "use built-in persistence/database (or bob/ent), transport/http, kernel/config, and platform/jobs; register legacy exceptions in pangolin.json archguard.allowedExternalModules",
			})
		}
	}
}

func matchesAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if p != "" && (s == p || strings.HasPrefix(s, p)) {
			return true
		}
	}
	return false
}

func checkDirectiveBudget(
	fset *token.FileSet,
	cfg Config,
	byDir map[string][]parsedFile,
	dirOrder []string,
	testFiles []parsedFile,
	out *[]Violation,
) {
	budget := cfg.MaxEscapeDirectives
	if cfg.EnforceZeroEscapeBudget {
		budget = 0
	}
	used := 0
	scan := func(pf parsedFile) {
		approved := map[string]bool{}
		for _, tok := range cfg.AllowedDirectives[pf.relSlash] {
			approved[strings.TrimPrefix(strings.TrimSpace(tok), "//")] = true
		}
		for _, cg := range pf.file.Comments {
			for _, c := range cg.List {
				for _, match := range reDirectiveToken.FindAllString(c.Text, -1) {
					if approved[match] {
						continue
					}
					used++
					if used > budget {
						*out = append(*out, Violation{
							Rule:        "DIRECTIVE_BUDGET_LOCK",
							File:        pf.relSlash,
							Line:        fset.Position(c.Pos()).Line,
							Message:     fmt.Sprintf("unapproved escape directive //%s exceeds budget (%d)", match, budget),
							Remediation: "remove the directive and use compliant panGOlin APIs, or obtain maintainer approval in pangolin.json archguard.allowedDirectives",
						})
					}
				}
			}
		}
	}
	for _, dirKey := range dirOrder {
		for _, pf := range byDir[dirKey] {
			scan(pf)
		}
	}
	for _, pf := range testFiles {
		scan(pf)
	}
}

func checkRBACBypass(fset *token.FileSet, pf parsedFile, out *[]Violation) {
	ast.Inspect(pf.file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Name != nil && forbiddenRBACNames[node.Name.Name] {
				*out = append(*out, Violation{
					Rule:        "AUTHZ_NO_RBAC_BYPASS",
					File:        pf.relSlash,
					Line:        fset.Position(node.Name.Pos()).Line,
					Message:     fmt.Sprintf("function/method %q bypasses fine-grained permission model", node.Name.Name),
					Remediation: "replace role/admin checks with explicit PermissionDefinition codes and policy.Require(ctx, authorizer, \"<module>.<action>.any\", nil)",
				})
			}
		case *ast.Field:
			for _, name := range node.Names {
				if forbiddenRBACNames[name.Name] {
					*out = append(*out, Violation{
						Rule:        "AUTHZ_NO_RBAC_BYPASS",
						File:        pf.relSlash,
						Line:        fset.Position(name.Pos()).Line,
						Message:     fmt.Sprintf("struct field %q bypasses fine-grained permission model", name.Name),
						Remediation: "remove role/admin boolean flags and enforce permissions through policy.Require or ResourcePolicy",
					})
				}
			}
		case *ast.BinaryExpr:
			if node.Op != token.EQL && node.Op != token.NEQ {
				return true
			}
			if (isRoleLikeExpr(node.X) && isForbiddenRoleLit(node.Y)) ||
				(isRoleLikeExpr(node.Y) && isForbiddenRoleLit(node.X)) {
				*out = append(*out, Violation{
					Rule:        "AUTHZ_NO_RBAC_BYPASS",
					File:        pf.relSlash,
					Line:        fset.Position(node.Pos()).Line,
					Message:     "role-name string comparison bypasses permission-based authorization and API key ceilings",
					Remediation: "use policy.Require(ctx, authorizer, \"<module>.<resource>.<action>\", nil) instead of comparing role strings",
				})
			}
		case *ast.SwitchStmt:
			if node.Tag == nil || !isRoleLikeExpr(node.Tag) || node.Body == nil {
				return true
			}
			for _, stmt := range node.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					if isForbiddenRoleLit(expr) {
						*out = append(*out, Violation{
							Rule:        "AUTHZ_NO_RBAC_BYPASS",
							File:        pf.relSlash,
							Line:        fset.Position(expr.Pos()).Line,
							Message:     "switch case compares role name against hardcoded privileged literal",
							Remediation: "replace role switches with granular PermissionDefinition codes and policy.Require",
						})
					}
				}
			}
		}
		return true
	})
}

func isRoleLikeExpr(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return strings.Contains(strings.ToLower(v.Name), "role")
	case *ast.SelectorExpr:
		return strings.Contains(strings.ToLower(v.Sel.Name), "role")
	default:
		return false
	}
}

func isForbiddenRoleLit(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	val := strings.ToLower(strings.TrimSpace(strings.Trim(lit.Value, `"`)))
	return forbiddenRoleLiterals[val]
}

func checkEndpointRequiresPolicy(fset *token.FileSet, pf parsedFile, out *[]Violation) {
	transportAliases := map[string]bool{}
	for alias, imp := range pf.imports {
		if imp == "github.com/pangolin-framework/pangolin/transport/http" || strings.HasSuffix(imp, "/transport/http") {
			transportAliases[alias] = true
		}
	}
	if len(transportAliases) == 0 {
		return
	}
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun := call.Fun
		switch g := fun.(type) {
		case *ast.IndexExpr:
			fun = g.X
		case *ast.IndexListExpr:
			fun = g.X
		}
		sel, ok := fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || !transportAliases[id.Name] || !endpointConstructors[sel.Sel.Name] {
			return true
		}
		hasPolicy := false
		for _, arg := range call.Args {
			optCall, ok := arg.(*ast.CallExpr)
			if !ok {
				continue
			}
			switch optFun := optCall.Fun.(type) {
			case *ast.SelectorExpr:
				if optID, ok := optFun.X.(*ast.Ident); ok && transportAliases[optID.Name] && policyOptionNames[optFun.Sel.Name] {
					hasPolicy = true
				}
			case *ast.Ident:
				if policyOptionNames[optFun.Name] {
					hasPolicy = true
				}
			}
		}
		if !hasPolicy {
			*out = append(*out, Violation{
				Rule:        "AUTHZ_ENDPOINT_REQUIRES_POLICY",
				File:        pf.relSlash,
				Line:        fset.Position(call.Pos()).Line,
				Message:     fmt.Sprintf("%s.%s must declare an explicit permission or public-entry policy option", id.Name, sel.Sel.Name),
				Remediation: "pass transport.WithPermission(\"<module>.<resource>.<action>\") or transport.WithPublicEntry(\"reason\", fn)",
			})
		}
		return true
	})
}

// CheckArchguardTestIntegrity verifies that the project's root archguard_test.go
// has not been deleted, excluded via build tags, skipped, or weakened by
// turning off required iron-cage flags.
func CheckArchguardTestIntegrity(rootDir string) []Violation {
	target := filepath.Join(rootDir, "archguard_test.go")
	raw, err := os.ReadFile(target)
	if err != nil {
		return []Violation{{
			Rule:        "ARCHGUARD_TAMPERED",
			File:        "archguard_test.go",
			Line:        1,
			Message:     "root archguard_test.go is missing or unreadable",
			Remediation: "restore archguard_test.go from pangolin new template with all strict flags enabled",
		}}
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, target, raw, parser.ParseComments)
	if err != nil {
		return []Violation{{
			Rule:        "ARCHGUARD_TAMPERED",
			File:        "archguard_test.go",
			Line:        1,
			Message:     fmt.Sprintf("archguard_test.go failed to parse: %v", err),
			Remediation: "fix syntax errors in archguard_test.go without removing guardrail checks",
		}}
	}

	var out []Violation
	for _, cg := range file.Comments {
		if cg.Pos() >= file.Package {
			break
		}
		for _, c := range cg.List {
			t := strings.TrimSpace(c.Text)
			if strings.HasPrefix(t, "//go:build") || strings.HasPrefix(t, "// +build") {
				out = append(out, Violation{
					Rule:        "ARCHGUARD_TAMPERED",
					File:        "archguard_test.go",
					Line:        fset.Position(c.Pos()).Line,
					Message:     "archguard_test.go contains a build constraint that can exclude guardrails from go test ./...",
					Remediation: "remove the //go:build / // +build constraint from archguard_test.go",
				})
			}
		}
	}

	hasCheckCall := false
	requiredFlags := map[string]bool{
		"EnforceModuleContracts":  false,
		"EnforceClockDiscipline":  false,
		"EnforceAppArchitecture":  false,
		"EnforceZeroEscapeBudget": false,
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				switch sel.Sel.Name {
				case "Skip", "Skipf", "SkipNow":
					out = append(out, Violation{
						Rule:        "ARCHGUARD_TAMPERED",
						File:        "archguard_test.go",
						Line:        fset.Position(node.Pos()).Line,
						Message:     fmt.Sprintf("archguard_test.go calls %s() to skip guardrails", sel.Sel.Name),
						Remediation: "remove t.Skip* calls and fix reported violations",
					})
				case "Check":
					hasCheckCall = true
				}
			}
		case *ast.CompositeLit:
			sel, ok := node.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Config" {
				return true
			}
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				if _, tracked := requiredFlags[k.Name]; !tracked {
					continue
				}
				if v, ok := kv.Value.(*ast.Ident); ok && v.Name == "true" {
					requiredFlags[k.Name] = true
				}
			}
		}
		return true
	})

	if !hasCheckCall {
		out = append(out, Violation{
			Rule:        "ARCHGUARD_TAMPERED",
			File:        "archguard_test.go",
			Line:        1,
			Message:     "archguard_test.go does not call archguard.Check",
			Remediation: "restore the archguard.Check(...) call inside TestArchitectureGuardrails",
		})
	}
	for _, name := range []string{"EnforceModuleContracts", "EnforceClockDiscipline", "EnforceAppArchitecture", "EnforceZeroEscapeBudget"} {
		if !requiredFlags[name] {
			out = append(out, Violation{
				Rule:        "ARCHGUARD_TAMPERED",
				File:        "archguard_test.go",
				Line:        1,
				Message:     fmt.Sprintf("archguard_test.go disables or omits required flag %s: true", name),
				Remediation: fmt.Sprintf("set %s: true in archguard.Config", name),
			})
		}
	}
	return out
}
