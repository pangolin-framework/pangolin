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
	isPaging := relSlash == "application/paging" || strings.HasPrefix(relSlash, "application/paging/")
	isPersistence := relSlash == "persistence" || strings.HasPrefix(relSlash, "persistence/")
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

		// Rule: application/paging is a pure stdlib contract (no internal, third-party, SQL, or HTTP imports).
		if isPaging && isForbiddenInPaging(imp, modulePath) {
			*out = append(*out, Violation{
				Rule:        "PAGING_CONTRACT_PURITY",
				File:        relSlash,
				Line:        line,
				Message:     fmt.Sprintf("application/paging imports forbidden non-stdlib package %q", imp),
				Remediation: "keep application/paging pure Go standard library without SQL, HTTP, or framework internal dependencies",
			})
		}

		// Rule: persistence/* must never depend back on application or application/paging.
		if isPersistence && isApplicationImport(imp, modulePath) {
			*out = append(*out, Violation{
				Rule:        "PERSISTENCE_NO_APPLICATION_IMPORT",
				File:        relSlash,
				Line:        line,
				Message:     fmt.Sprintf("persistence package imports application package %q", imp),
				Remediation: "keep persistence/database independent of application contracts; translate in repository/reader adapters",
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

		// Rule: AI/MCP SDKs, bridge packages, and core layers remain strictly isolated.
		if msg, rem := checkAIModuleIsolation(relSlash, imp, modulePath); msg != "" {
			*out = append(*out, Violation{
				Rule:        "AI_MODULE_ISOLATION",
				File:        relSlash,
				Line:        line,
				Message:     msg,
				Remediation: rem,
			})
		}

		// Rule: v0.12 decisions, workflow/cel, webauthn, and scim isolation.
		if msg, rem := checkV012ModuleIsolation(relSlash, imp, modulePath); msg != "" {
			*out = append(*out, Violation{
				Rule:        "V012_MODULE_ISOLATION",
				File:        relSlash,
				Line:        line,
				Message:     msg,
				Remediation: rem,
			})
		}

		// Rule: mail and mailtemplate two-layer & go-mail SDK isolation.
		if msg, rem := checkMailModuleIsolation(relSlash, imp, modulePath); msg != "" {
			*out = append(*out, Violation{
				Rule:        "MAIL_MODULE_ISOLATION",
				File:        relSlash,
				Line:        line,
				Message:     msg,
				Remediation: rem,
			})
		}
	}
}

func checkMailModuleIsolation(relSlash, imp, modulePath string) (string, string) {
	prefix := strings.TrimSuffix(modulePath, "/")
	if prefix == "" {
		return "", ""
	}
	inDir := func(dir string) bool {
		return relSlash == dir || strings.HasPrefix(relSlash, dir+"/")
	}
	matchesImp := func(target string) bool {
		return target != "" && (imp == target || strings.HasPrefix(imp, target+"/"))
	}

	// Only platform/mail/gomail may import github.com/wneessen/go-mail.
	if !inDir("platform/mail/gomail") && !strings.HasSuffix(prefix, "/platform/mail/gomail") && matchesImp("github.com/wneessen/go-mail") {
		return fmt.Sprintf("package %q imports go-mail SDK %q outside platform/mail/gomail", relSlash, imp),
			"keep github.com/wneessen/go-mail strictly encapsulated inside platform/mail/gomail"
	}

	// Core layers must never import optional Layer 2 mail/mailtemplate modules.
	for _, core := range []string{"kernel", "application", "domain", "persistence", "security", "tenancy", "events", "platform", "transport"} {
		if inDir(core) {
			for _, mod := range []string{"modules/mail", "modules/mailtemplate"} {
				if matchesImp(prefix + "/" + mod) {
					return fmt.Sprintf("core package %q imports optional module %q", relSlash, imp),
						"keep core layers independent of modules/mail and modules/mailtemplate"
				}
			}
		}
	}

	// Only dedicated HTTP sub-packages may import transport/http.
	if matchesImp(prefix + "/transport/http") {
		if (inDir("modules/mail") && !inDir("modules/mail/http")) ||
			(inDir("modules/mailtemplate") && !inDir("modules/mailtemplate/http")) {
			return fmt.Sprintf("non-HTTP mail package %q imports transport/http (%q)", relSlash, imp),
				"move HTTP handlers into modules/mail/http or modules/mailtemplate/http"
		}
	}

	// modules/mail and modules/mailtemplate must stay decoupled from each other.
	if inDir("modules/mail") && !inDir("modules/mailtemplate") && matchesImp(prefix+"/modules/mailtemplate") {
		return fmt.Sprintf("modules/mail package %q imports modules/mailtemplate (%q)", relSlash, imp),
			"keep modules/mail and modules/mailtemplate decoupled via platform/mail interfaces"
	}
	if inDir("modules/mailtemplate") && matchesImp(prefix+"/modules/mail") {
		return fmt.Sprintf("modules/mailtemplate package %q imports modules/mail (%q)", relSlash, imp),
			"use the narrow MailSender interface instead of importing modules/mail"
	}

	return "", ""
}

func checkV012ModuleIsolation(relSlash, imp, modulePath string) (string, string) {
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

	// Core layers must never import optional v0.12 modules.
	for _, core := range []string{"kernel", "application", "domain", "persistence", "security", "tenancy", "events", "platform", "transport"} {
		if inDir(core) {
			for _, mod := range []string{"modules/decisions", "modules/scim", "modules/identity/webauthn"} {
				if matchesImp(prefix + "/" + mod) {
					return fmt.Sprintf("core package %q imports optional v0.12 module %q", relSlash, imp),
						"keep core layers independent of optional decisions, scim, and webauthn modules"
				}
			}
		}
	}

	// modules/decisions (excluding modules/decisions/ai and modules/decisions/policy) must stay isolated from AI/MCP, workflow, scim, and HTTP.
	if inDir("modules/decisions") && !inDir("modules/decisions/ai") && !inDir("modules/decisions/policy") {
		for _, target := range []string{
			"modules/ai", "modules/aitools", "modules/aiagent", "modules/aiworkspace",
			"modules/mcp", "modules/workflow", "modules/scim", "transport/http",
		} {
			if matchesImp(prefix + "/" + target) {
				return fmt.Sprintf("decisions package %q imports forbidden package %q", relSlash, imp),
					"keep cross-module integrations inside dedicated bridge packages (e.g. modules/decisions/ai or modules/workflow/cel)"
			}
		}
	}

	// modules/workflow (excluding modules/workflow/cel) must never import modules/decisions.
	if inDir("modules/workflow") && !inDir("modules/workflow/cel") {
		if matchesImp(prefix + "/modules/decisions") {
			return fmt.Sprintf("workflow core package %q imports modules/decisions (%q)", relSlash, imp),
				"keep workflow core decoupled from decisions; place CEL condition bridges inside modules/workflow/cel"
		}
	}

	// modules/scim (excluding modules/scim/http) must never import transport/http.
	if inDir("modules/scim") && !inDir("modules/scim/http") {
		if matchesImp(prefix + "/transport/http") {
			return fmt.Sprintf("non-HTTP SCIM package %q imports transport/http (%q)", relSlash, imp),
				"move HTTP adapters strictly into modules/scim/http"
		}
	}

	// modules/identity (excluding modules/identity/http and modules/identity/webauthn) must never import scim or webauthn.
	if inDir("modules/identity") && !inDir("modules/identity/http") && !inDir("modules/identity/webauthn") {
		for _, target := range []string{"modules/scim", "modules/identity/webauthn"} {
			if matchesImp(prefix + "/" + target) {
				return fmt.Sprintf("identity core package %q imports %q", relSlash, imp),
					"keep modules/identity core decoupled from webauthn and scim"
			}
		}
	}

	return "", ""
}

func checkAIModuleIsolation(relSlash, imp, modulePath string) (string, string) {
	prefix := strings.TrimSuffix(modulePath, "/")
	inDir := func(dir string) bool {
		return relSlash == dir || strings.HasPrefix(relSlash, dir+"/")
	}
	matchesImp := func(target string) bool {
		return target != "" && (imp == target || strings.HasPrefix(imp, target+"/"))
	}

	// Core layers must never import AI/MCP optional modules.
	for _, core := range []string{"kernel", "application", "domain", "persistence", "security", "tenancy", "events", "platform", "transport"} {
		if inDir(core) && prefix != "" {
			for _, aiMod := range []string{"modules/ai", "modules/aitools", "modules/aiagent", "modules/aiworkspace", "modules/mcp"} {
				if matchesImp(prefix + "/" + aiMod) {
					return fmt.Sprintf("core package %q imports optional AI/MCP module %q", relSlash, imp),
						"keep core layers independent of optional AI/MCP modules"
				}
			}
		}
	}

	// Root AI/tools/agent/workspace packages must never import external AI/MCP SDKs.
	isOpenAISub := inDir("modules/ai/openai")
	isMCPSub := inDir("modules/mcp")
	if !isOpenAISub && !isMCPSub &&
		(inDir("modules/ai") || inDir("modules/aitools") || inDir("modules/aiagent") || inDir("modules/aiworkspace")) {
		if strings.HasPrefix(imp, "github.com/openai/openai-go") {
			return fmt.Sprintf("root AI package %q imports OpenAI SDK %q", relSlash, imp),
				"keep OpenAI SDK strictly encapsulated inside modules/ai/openai"
		}
		if strings.HasPrefix(imp, "github.com/modelcontextprotocol/go-sdk") {
			return fmt.Sprintf("root AI package %q imports MCP SDK %q", relSlash, imp),
				"keep MCP Go SDK strictly encapsulated inside modules/mcp"
		}
	}

	// Only dedicated HTTP bridge packages may import transport/http.
	if prefix != "" && matchesImp(prefix+"/transport/http") {
		if (inDir("modules/ai") && !isOpenAISub) ||
			(inDir("modules/aitools") && !inDir("modules/aitools/toolhttp")) ||
			(inDir("modules/aiagent") && !inDir("modules/aiagent/http")) ||
			inDir("modules/aiworkspace") {
			return fmt.Sprintf("non-bridge AI package %q imports transport/http (%q)", relSlash, imp),
				"move HTTP projections into dedicated bridge packages (modules/aitools/toolhttp or modules/aiagent/http)"
		}
	}

	// modules/ai (excluding modules/ai/openai) stays decoupled from higher AI/MCP modules.
	if inDir("modules/ai") && !isOpenAISub && prefix != "" {
		for _, upper := range []string{"modules/aitools", "modules/aiagent", "modules/aiworkspace", "modules/mcp"} {
			if matchesImp(prefix + "/" + upper) {
				return fmt.Sprintf("modules/ai imports higher-level module %q", imp),
					"keep modules/ai provider-neutral and decoupled from tools, agent, workspace, and MCP"
			}
		}
	}

	return "", ""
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

func isForbiddenInPaging(imp, modulePath string) bool {
	if imp == "database/sql" || imp == "database/sql/driver" || imp == "net/http" {
		return true
	}
	if modulePath != "" && (imp == modulePath || strings.HasPrefix(imp, modulePath+"/")) {
		return true
	}
	firstSeg, _, _ := strings.Cut(imp, "/")
	return strings.Contains(firstSeg, ".")
}

func isApplicationImport(imp, modulePath string) bool {
	if modulePath == "" {
		return false
	}
	prefix := strings.TrimSuffix(modulePath, "/") + "/application"
	return imp == prefix || strings.HasPrefix(imp, prefix+"/")
}
