package archguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hasRule(vs []Violation, rule string) bool {
	for _, v := range vs {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func TestAppArchitectureIronCage(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, root, "go.mod", `module example.com/demo

go 1.27

require (
	github.com/gin-gonic/gin v1.10.0
	github.com/pangolin-framework/pangolin v0.11.1
	gorm.io/gorm v1.25.0
)
`)
	// Shadow package outside allowed dirs.
	writeTempFile(t, root, "internal/orders/service.go", `package orders
type Order struct {
	IsAdmin bool
}
func CheckRole(role string) bool {
	return role == "admin"
}
func SwitchRole(userRole string) bool {
	switch userRole {
	case "owner":
		return true
	}
	return false
}
`)
	// Entrypoint integrity violation.
	writeTempFile(t, root, "cmd/api/main.go", `package main
import (
	"database/sql"
	"net/http"
)
func main() {
	_, _ = sql.Open("pgx", "dsn")
	_ = http.ListenAndServe(":8080", nil)
}
`)
	// Module missing endpoint policy + unbounded http.
	writeTempFile(t, root, "modules/items/routes.go", `package items
import (
	"context"
	"net/http"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)
func Mount(ep *transport.Endpoints) {
	_, _ = transport.QueryEndpoint[string](ep, func(context.Context, transport.QueryInput) (string, error) { return "", nil })
	_, _ = transport.TypedQueryEndpoint[string, string](ep, func(context.Context, transport.TypedQueryInput[string]) (string, error) { return "", nil })
	http.HandleFunc("/x", nil)
}
//archguard:allow-raw-sql reason=unapproved test escape
`)
	// Approved directive in separate file should not trip budget.
	writeTempFile(t, root, "foundation/ok.go", `package foundation
//archguard:allow-raw-sql reason=startup migration
func Ok() {}
`)

	vs, err := Check(Config{
		RootDir:                 root,
		ModulePath:              "example.com/demo",
		EnforceAppArchitecture:  true,
		EnforceZeroEscapeBudget: true,
		AllowedExternalModules:  []string{"gorm.io/gorm"},
		AllowedDirectives: map[string][]string{
			"foundation/ok.go": {"//archguard:allow-raw-sql"},
		},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, want := range []string{
		"APP_NO_SHADOW_PACKAGES",
		"APP_ENTRYPOINT_INTEGRITY",
		"HTTP_NO_UNBOUNDED_MUX_OR_SERVE",
		"GOMOD_NO_COMPETING_STACK",
		"DIRECTIVE_BUDGET_LOCK",
		"AUTHZ_NO_RBAC_BYPASS",
		"AUTHZ_ENDPOINT_REQUIRES_POLICY",
	} {
		if !hasRule(vs, want) {
			t.Errorf("expected violation rule %s, got: %v", want, vs)
		}
	}
	// gorm.io/gorm was explicitly allowed; gin was not.
	for _, v := range vs {
		if v.Rule == "GOMOD_NO_COMPETING_STACK" && strings.Contains(v.Message, "gorm.io/gorm") {
			t.Errorf("allowed module gorm.io/gorm should not be flagged: %v", v)
		}
		if v.Rule == "DIRECTIVE_BUDGET_LOCK" && v.File == "foundation/ok.go" {
			t.Errorf("approved directive in foundation/ok.go should not be flagged: %v", v)
		}
	}
}

func TestAppArchitectureCleanPasses(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, root, "go.mod", "module example.com/clean\n\ngo 1.27\n")
	writeTempFile(t, root, "cmd/api/main.go", `package main
import (
	"context"
	"example.com/clean/internal/app"
)
func main() { _ = app.Run(context.Background()) }
`)
	writeTempFile(t, root, "modules/items/routes.go", `package items
import (
	"context"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)
func Mount(ep *transport.Endpoints) {
	_, _ = transport.QueryEndpoint(ep, func(context.Context, transport.QueryInput) (string, error) { return "", nil }, transport.WithPermission("items.read"))
	_, _ = transport.TypedQueryEndpoint(ep, func(context.Context, transport.TypedQueryInput[string]) (string, error) { return "", nil }, transport.WithPermission("items.read"))
	_, _ = transport.QueryEndpoint(ep, func(context.Context, transport.QueryInput) (string, error) { return "", nil }, transport.WithPublicEntry("health check", func(context.Context) error { return nil }))
}
`)
	vs, err := Check(Config{
		RootDir:                 root,
		ModulePath:              "example.com/clean",
		EnforceAppArchitecture:  true,
		EnforceZeroEscapeBudget: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations, got: %v", vs)
	}
}

func TestCheckArchguardTestIntegrity(t *testing.T) {
	// Missing file.
	empty := t.TempDir()
	if vs := CheckArchguardTestIntegrity(empty); !hasRule(vs, "ARCHGUARD_TAMPERED") {
		t.Fatalf("expected ARCHGUARD_TAMPERED for missing file, got %v", vs)
	}
	// Valid file.
	good := t.TempDir()
	writeTempFile(t, good, "archguard_test.go", `package app_test
import (
	"testing"
	"github.com/pangolin-framework/pangolin/tools/archguard"
)
func TestArchitectureGuardrails(t *testing.T) {
	_, _ = archguard.Check(archguard.Config{
		RootDir:                 ".",
		EnforceModuleContracts:  true,
		EnforceClockDiscipline:  true,
		EnforceAppArchitecture:  true,
		EnforceZeroEscapeBudget: true,
	})
}
`)
	if vs := CheckArchguardTestIntegrity(good); len(vs) != 0 {
		t.Fatalf("expected valid archguard_test.go to pass, got %v", vs)
	}
	// Tampered: build tag + Skip + missing EnforceZeroEscapeBudget.
	bad := t.TempDir()
	writeTempFile(t, bad, "archguard_test.go", `//go:build ignore

package app_test
import (
	"testing"
	"github.com/pangolin-framework/pangolin/tools/archguard"
)
func TestArchitectureGuardrails(t *testing.T) {
	t.Skip("nope")
	_, _ = archguard.Check(archguard.Config{
		RootDir:                ".",
		EnforceModuleContracts: true,
		EnforceClockDiscipline: true,
		EnforceAppArchitecture: true,
	})
}
`)
	vs := CheckArchguardTestIntegrity(bad)
	if len(vs) < 3 {
		t.Fatalf("expected multiple ARCHGUARD_TAMPERED findings, got %v", vs)
	}
}
