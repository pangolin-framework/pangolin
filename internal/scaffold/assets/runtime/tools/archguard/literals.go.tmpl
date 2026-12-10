package archguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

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
