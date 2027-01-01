package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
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
	out, err := exec.Command("go", "-C", dir, "test", "-count=1", "./modules/gitrepo/...").CombinedOutput()
	if err != nil {
		t.Fatalf("generated external scope module tests failed:\n%s", out)
	}
}
