package archguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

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
	inDir := func(dir string) bool {
		return relSlash == dir || strings.HasPrefix(relSlash, dir+"/")
	}
	matchesImp := func(target string) bool {
		return imp == target || strings.HasPrefix(imp, target+"/")
	}

	if inDir("modules/objecttags") {
		inShareLinkBridge := inDir("modules/objecttags/sharelink")
		forbidden := []string{
			prefix + "/modules/objectversioning",
			prefix + "/platform/blob",
		}
		if !inShareLinkBridge {
			forbidden = append([]string{prefix + "/modules/sharelink"}, forbidden...)
		}
		for _, f := range forbidden {
			if matchesImp(f) {
				if inShareLinkBridge {
					return fmt.Sprintf("objecttags/sharelink bridge imports unrelated optional module %q", imp),
						"limit modules/objecttags/sharelink strictly to objecttags and sharelink"
				}
				return fmt.Sprintf("objecttags core imports sibling optional module %q", imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/objecttags/sharelink)"
			}
		}
	}

	if inDir("modules/objectversioning") {
		inBlobBridge := inDir("modules/objectversioning/blob")
		forbidden := []string{
			prefix + "/modules/objecttags",
			prefix + "/modules/sharelink",
		}
		if !inBlobBridge {
			forbidden = append([]string{prefix + "/platform/blob"}, forbidden...)
		}
		for _, f := range forbidden {
			if matchesImp(f) {
				if inBlobBridge {
					return fmt.Sprintf("objectversioning/blob bridge imports unrelated optional module %q", imp),
						"limit modules/objectversioning/blob strictly to objectversioning and platform/blob"
				}
				return fmt.Sprintf("objectversioning core imports sibling optional module %q", imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/objectversioning/blob)"
			}
		}
	}

	if inDir("modules/sharelink") {
		for _, f := range []string{
			prefix + "/modules/objecttags",
			prefix + "/modules/objectversioning",
			prefix + "/platform/blob",
		} {
			if matchesImp(f) {
				return fmt.Sprintf("sharelink imports sibling optional module %q", imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/objecttags/sharelink)"
			}
		}
	}

	if inDir("platform/blob") {
		for _, f := range []string{
			prefix + "/modules/objectversioning",
			prefix + "/modules/objecttags",
			prefix + "/modules/sharelink",
		} {
			if matchesImp(f) {
				return fmt.Sprintf("platform/blob imports optional business module %q", imp),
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
