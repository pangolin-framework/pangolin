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
