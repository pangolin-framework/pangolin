package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestScopePresetGeneratesValidModule(t *testing.T) {
	dir := create(t, false)
	if code, out := invoke(t, dir, "module", "add", "project", "--preset", "scope", "--kind", "harbor.project", "--parent", "org.organization"); code != 0 {
		t.Fatalf("module add --preset scope failed (%d): %s", code, out)
	}
	if code, out := invoke(t, dir, "module", "add", "artifact", "--preset", "crud"); code != 0 {
		t.Fatalf("module add --preset crud failed (%d): %s", code, out)
	}
	modRaw, err := os.ReadFile(filepath.Join(dir, "modules", "project", "module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(modRaw), `ScopeKind = "harbor.project"`) || !strings.Contains(string(modRaw), `ParentKind: "org.organization"`) {
		t.Fatalf("unexpected generated project module.go:\n%s", modRaw)
	}
	if code, out := invoke(t, dir, "check"); code != 0 {
		t.Fatalf("pangolin check failed (%d): %s", code, out)
	}
	out, err := exec.Command("go", "-C", dir, "test", "./modules/project/...").CombinedOutput()
	if err != nil {
		t.Fatalf("generated project scope module tests failed:\n%s", out)
	}
}

func TestScopePresetExternalAuthorityGeneratesPitOfSuccessModule(t *testing.T) {
	dir := create(t, false)
	// Invalid --authority and --authority external with non-scope preset are rejected.
	if code, out := invoke(t, dir, "module", "add", "badauth", "--preset", "scope", "--authority", "magic"); code == 0 || !strings.Contains(out, "unsupported --authority") {
		if code == 0 {
			t.Fatalf("expected invalid --authority rejected, got code=%d out=%s", code, out)
		}
	}
	if code, _ := invoke(t, dir, "module", "add", "badpreset", "--preset", "service", "--authority", "external"); code == 0 {
		t.Fatal("expected --authority external rejected for non-scope preset")
	}

	if code, out := invoke(t, dir, "module", "add", "gitrepo", "--preset", "scope", "--kind", "git.repo", "--parent", "tenant", "--authority", "external"); code != 0 {
		t.Fatalf("module add --preset scope --authority external failed (%d): %s", code, out)
	}
	for _, rel := range []string{"module.go", "authority.go", "gitrepo_test.go", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, "modules", "gitrepo", rel)); err != nil {
			t.Fatalf("missing generated file %s: %v", rel, err)
		}
	}
	modRaw, err := os.ReadFile(filepath.Join(dir, "modules", "gitrepo", "module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(modRaw), "AuthorizeFunc") || strings.Contains(string(modRaw), "CustomAuthorizeEscapeHatch") {
		t.Fatalf("external scope preset must not emit custom AuthorizeFunc/escape hatch:\n%s", modRaw)
	}
	if code, out := invoke(t, dir, "check"); code != 0 {
		t.Fatalf("pangolin check failed (%d): %s", code, out)
	}
	checkGeneratedExternalRegistry(t, dir, false)
}

func TestExternalRegistryWithOrganization(t *testing.T) {
	dir := create(t, true)
	if code, out := invoke(t, dir, "module", "add", "gitrepo", "--preset", "scope", "--kind", "git.repo", "--parent", "org.organization", "--authority", "external"); code != 0 {
		t.Fatal(out)
	}
	checkGeneratedExternalRegistry(t, dir, true)
}

func checkGeneratedExternalRegistry(t *testing.T, dir string, org bool) {
	t.Helper()
	for _, engine := range []string{"postgres", "mysql", "sqlite"} {
		path := filepath.Join(dir, "framework", "modules", "externalcred", "database", "migrations_"+engine, "4980003_oauth_generations.sql")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("generated credential migration: %v", err)
		}
	}
	// Construct the actual registry without starting database or event clients.
	factory := `package foundation

import (
	"github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func NewTestScopes() (*scope.Registry, error) {
	return newScopes(AuthorityDB{}, cache.Nop(), cache.Options{})
}
`
	if org {
		factory = `package foundation

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testUnits struct{ uow.UnitOfWorkManager }

func NewTestScopes() (*scope.Registry, error) {
	rt, err := newOrganizationRuntime(AuthorityDB{}, organizationReader{pool: &pgxpool.Pool{}}, testUnits{}, EventEffects{})
	if err != nil {
		return nil, err
	}
	return newOrganizationScopesProjection(rt), nil
}
`
	}
	for name, src := range map[string]string{
		"export_test.go": factory,
		"registry_test.go": `package foundation_test

import (
	"testing"

	"example.com/bookstore/foundation"
	_ "example.com/bookstore/modules"
)

func TestGeneratedScopeRegistry(t *testing.T) {
	perms, err := foundation.RegisteredPermissionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"git.repo.read", "git.repo.write", "git.repo.manage"} {
		if err := perms.ValidateForScope(code, "git.repo"); err != nil {
			t.Fatal(err)
		}
		if err := perms.ValidateForScope(code, "tenant"); err == nil {
			t.Fatal("unexpected tenant permission")
		}
	}
	for range 2 {
		r, err := foundation.NewTestScopes()
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Require("tenant", "git.repo"); err != nil {
			t.Fatal(err)
		}
		reg, ok := r.KindRegistration("git.repo")
		if !ok || len(reg.Parents) != 1 || reg.Parents[0].ParentKind != expectedParent {
			t.Fatal("missing parent edge")
		}
	}
}
`,
	} {
		parent := "tenant"
		if org {
			parent = "org.organization"
		}
		src = strings.ReplaceAll(src, "expectedParent", strconv.Quote(parent))
		if err := os.WriteFile(filepath.Join(dir, "foundation", name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("go", "-C", dir, "test", "-count=1", "-run", "TestGeneratedScopeRegistry|TestExternalScopeModulePitOfSuccess", "./foundation", "./modules/gitrepo/...").CombinedOutput()
	if err != nil {
		t.Fatalf("generated external scope module tests failed:\n%s", out)
	}
}
