// Generator regression for foundation-based composition: framework dependency
// names translate into the foundation Type edge, and a generated user module
// receives framework services through typed constructor injection, verified by
// building the generated project sources.
package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const catalogServiceGo = `package catalog

import (
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"example.com/bookstore/foundation"
)

// CatalogService consumes the published framework contracts strictly by type:
// typed constructor injection, no low-level tokens and no app-root import.
type CatalogService struct {
	units   uow.UnitOfWorkManager
	scopes  foundation.ScopeAccess
	publish *outbox.Publisher
	idem    *idempotency.Store
}

func NewCatalogService(units uow.UnitOfWorkManager, scopes foundation.ScopeAccess, publish *outbox.Publisher, idem *idempotency.Store) *CatalogService {
	return &CatalogService{units: units, scopes: scopes, publish: publish, idem: idem}
}
`

// TestGeneratedTypedFrameworkInjection builds generated projects in which a
// user module declares framework dependency names and injects the published
// foundation contracts through its constructor; both profiles must compile.
func TestGeneratedTypedFrameworkInjection(t *testing.T) {
	for _, withOrg := range []bool{false, true} {
		dir := create(t, withOrg)
		if code, out := invoke(t, dir, "module", "add", "catalog", "--depends", "persistence,authorization"); code != 0 {
			t.Fatalf("%s: %s", dir, out)
		}
		if code, out := invoke(t, dir, "module", "add", "prices", "--depends", "catalog"); code != 0 {
			t.Fatalf("%s chained module add: %s", dir, out)
		}
		module, err := os.ReadFile(filepath.Join(dir, "modules", "catalog", "module.go"))
		if err != nil {
			t.Fatal(err)
		}
		raw := string(module)
		if !strings.Contains(raw, "module.Of[foundation.Module]()") || !strings.Contains(raw, "example.com/bookstore/foundation") {
			t.Fatalf("%s: generated module misses the foundation Type edge:\n%s", dir, raw)
		}
		prices, err := os.ReadFile(filepath.Join(dir, "modules", "prices", "module.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(prices), "module.Of[catalog.Module]()") && !strings.Contains(string(prices), "module.Of[m_catalog.Module]()") {
			t.Fatalf("%s: chained Type edge missing:\n%s", dir, prices)
		}
		if err = os.WriteFile(filepath.Join(dir, "modules", "catalog", "service.go"), []byte(catalogServiceGo), 0o644); err != nil {
			t.Fatal(err)
		}
		// Wire the typed constructor exactly the way the generated Configure
		// comment suggests: an ordinary Add, nothing low-level.
		wired := strings.Replace(raw, "func (m *Module) Configure(b module.RootBuilder) error { return nil }", "func (m *Module) Configure(b module.RootBuilder) error {\n\treturn b.Services().Add(NewCatalogService, module.Singleton())\n}", 1)
		if wired == raw {
			t.Fatalf("%s: generated Configure line not found:\n%s", dir, raw)
		}
		if err = os.WriteFile(filepath.Join(dir, "modules", "catalog", "module.go"), []byte(wired), 0o644); err != nil {
			t.Fatal(err)
		}
		build := exec.Command("go", "-C", dir, "build", "./...")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%s: generated typed injection project does not build:\n%s", dir, out)
		}
		vet := exec.Command("go", "-C", dir, "vet", "./modules/...")
		if out, err := vet.CombinedOutput(); err != nil {
			t.Fatalf("%s: generated typed injection project does not vet:\n%s", dir, out)
		}
	}
}

func TestGeneratedMigrationScanIgnoresQueriesAndOrgPermissionsComplete(t *testing.T) {
	const migrationScanTestGo = `package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationScanIgnoresQueriesAndRejectsBadMigration(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	gotApp, err := maxUserMigrationPrefix()
	if err != nil || gotApp != 5000002 {
		t.Fatalf("maxUserMigrationPrefix() = %d, %v; want 5000002, nil", gotApp, err)
	}
	gotMig, err := expectedVersion()
	if err != nil || gotMig != 5000002 {
		t.Fatalf("expectedVersion() = %d, %v; want 5000002, nil", gotMig, err)
	}

	badPath := filepath.Join("modules", "catalog", "migrations", "bad.sql")
	if err := os.WriteFile(badPath, []byte("-- +goose Up\nSELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(badPath) })

	if _, err := maxUserMigrationPrefix(); err == nil || !strings.Contains(err.Error(), "invalid module migration filename") {
		t.Fatalf("maxUserMigrationPrefix bad file: got %v", err)
	}
	if _, err := expectedVersion(); err == nil || !strings.Contains(err.Error(), "invalid module migration filename") {
		t.Fatalf("expectedVersion bad file: got %v", err)
	}
}
`
	const orgPermissionsTestGo = `package foundation

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestOrgPermissionsRegistryAndOwnerGrants(t *testing.T) {
	reg, err := RegisteredPermissionRegistry()
	if err != nil {
		t.Fatalf("RegisteredPermissionRegistry: %v", err)
	}
	wantPerms := []string{
		"books.read",
		"books.write",
		"tenant.enterprise.create",
		"tenant.organization.create",
		"tenant.scope.recover",
		"tenant.organization.export",
		"tenant.organization.import",
		"organization.create",
		"organization.directory",
		"organization.membership.set",
		"organization.membership.remove",
		"organization.transfer",
		"enterprise.organization.create",
		"enterprise.organizations.list",
		"enterprise.organization.attach",
		"enterprise.organization.detach",
		"enterprise.organization.join-as-owner",
		"enterprise.role.set",
		"scope.suspended",
		"scope.active",
		"scope.archived",
	}
	for _, code := range wantPerms {
		if !reg.Has(code) {
			t.Fatalf("missing registered permission %q", code)
		}
	}

	store, authz, err := newPolicyStore()
	if err != nil {
		t.Fatalf("newPolicyStore: %v", err)
	}
	ctx := context.Background()
	entScope := scope.ScopeRef{TenantID: "tenant-a", Kind: "org.enterprise", ID: "00000000-0000-4000-8000-000000000001"}
	orgScope := scope.ScopeRef{TenantID: "tenant-a", Kind: "org.organization", ID: "00000000-0000-4000-8000-000000000002"}
	for _, target := range []scope.ScopeRef{entScope, orgScope} {
		if _, err := store.CreateRole(ctx, policy.Role{Scope: target, ID: "owner", Name: "owner"}); err != nil {
			t.Fatalf("CreateRole(%v): %v", target, err)
		}
		for _, code := range orgOwnerPermissions() {
			if err := store.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: "owner", Permission: code, Decision: policy.Allow}); err != nil {
				t.Fatalf("SetGrant(%v, %s): %v", target, code, err)
			}
		}
		if err := store.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, RoleID: "owner"}); err != nil {
			t.Fatalf("AssignRole(%v): %v", target, err)
		}
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	if err := authz.AuthorizePrincipal(ctx, entScope, alice, "enterprise.organization.create"); err != nil {
		t.Fatalf("expected alice authorized for enterprise.organization.create: %v", err)
	}
	if err := authz.AuthorizePrincipal(ctx, orgScope, alice, "books.write"); err != nil {
		t.Fatalf("expected alice authorized for books.write: %v", err)
	}
	if err := authz.AuthorizePrincipal(ctx, entScope, bob, "enterprise.organization.create"); err == nil {
		t.Fatal("expected bob denied for enterprise.organization.create")
	}
	if err := authz.AuthorizePrincipal(ctx, orgScope, bob, "books.write"); err == nil {
		t.Fatal("expected bob denied for books.write")
	}
}
`

	for _, withOrg := range []bool{false, true} {
		profile := "tenant-only"
		if withOrg {
			profile = "organization-enabled"
		}
		t.Run(profile, func(t *testing.T) {
			dir := create(t, withOrg)
			if code, out := invoke(t, dir, "module", "add", "catalog", "--depends", "persistence,authorization"); code != 0 {
				t.Fatalf("module add catalog: %s", out)
			}
			// Inject a numeric query SQL file under modules/books/infrastructure/queries/.
			// It must be ignored by migrate create, CRUD preset numbering, and runtime scanning.
			numericQuery := filepath.Join(dir, "modules", "books", "infrastructure", "queries", "9999999_extra.sql")
			if err := os.WriteFile(numericQuery, []byte("SELECT 1;\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if code, out := invoke(t, dir, "migrate", "create", "add_catalog", "--module", "catalog"); code != 0 {
				t.Fatalf("migrate create add_catalog: %s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "modules", "catalog", "migrations", "5000001_add_catalog.sql")); err != nil {
				t.Fatalf("expected 5000001_add_catalog.sql ignoring query SQL: %v", err)
			}
			if code, out := invoke(t, dir, "module", "add", "orders", "--preset", "crud", "--depends", "persistence,authorization"); code != 0 {
				t.Fatalf("module add orders --preset crud: %s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "modules", "orders", "migrations", "5000002_orders.sql")); err != nil {
				t.Fatalf("expected 5000002_orders.sql ignoring query SQL: %v", err)
			}

			if err := os.WriteFile(filepath.Join(dir, "internal", "app", "migration_scan_test.go"), []byte(migrationScanTestGo), 0o644); err != nil {
				t.Fatal(err)
			}
			if withOrg {
				if err := os.WriteFile(filepath.Join(dir, "foundation", "org_permissions_test.go"), []byte(orgPermissionsTestGo), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if code, out := invoke(t, dir, "check"); code != 0 {
				t.Fatalf("pangolin check failed: %s", out)
			}
			testCmd := exec.Command("go", "-C", dir, "test", "-count=1", "./...")
			if out, err := testCmd.CombinedOutput(); err != nil {
				t.Fatalf("generated project go test ./... failed: %v\n%s", err, out)
			}
		})
	}
}

func TestGeneratedAppUsesRuntimeStartupChecks(t *testing.T) {
	for _, withOrg := range []bool{false, true} {
		profile := "tenant-only"
		if withOrg {
			profile = "organization-enabled"
		}
		t.Run(profile, func(t *testing.T) {
			dir := create(t, withOrg)
			rawBytes, err := os.ReadFile(filepath.Join(dir, "internal", "app", "app.go"))
			if err != nil {
				t.Fatal(err)
			}
			src := string(rawBytes)
			if !strings.Contains(src, "StartupChecks:  []func(context.Context, module.Runtime) error{checkStartupCompatibility}") {
				t.Fatalf("internal/app/app.go does not register checkStartupCompatibility on runtime.Options.StartupChecks:\n%s", src)
			}
			_, checkBody, ok := strings.Cut(src, "func checkStartupCompatibility(")
			if !ok || !strings.Contains(checkBody, "postgres.ValidateAppRole") || !strings.Contains(checkBody, "CheckCompatibility") {
				t.Fatalf("checkStartupCompatibility missing expected validation calls:\n%s", src)
			}
			_, startAndRest, ok := strings.Cut(src, "func (ra *rootApplication) Start(")
			if !ok {
				t.Fatalf("rootApplication.Start not found:\n%s", src)
			}
			startBody, _, ok := strings.Cut(startAndRest, "\nfunc ")
			if !ok || strings.Contains(startBody, "checkStartupCompatibility") || strings.Contains(startBody, "checkAndResolve") {
				t.Fatalf("rootApplication.Start must not invoke startup compatibility checks directly:\n%s", startBody)
			}
			if code, out := invoke(t, dir, "check"); code != 0 {
				t.Fatalf("pangolin check failed: %s", out)
			}
			if out, err := exec.Command("go", "-C", dir, "build", "./...").CombinedOutput(); err != nil {
				t.Fatalf("generated project go build ./... failed: %v\n%s", err, out)
			}
			if out, err := exec.Command("go", "-C", dir, "test", "-count=1", "./...").CombinedOutput(); err != nil {
				t.Fatalf("generated project go test ./... failed: %v\n%s", err, out)
			}
		})
	}
}
