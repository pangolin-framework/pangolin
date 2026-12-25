package scaffold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewGeneratesAIFilesAndPostgresRLS(t *testing.T) {
	root := t.TempDir()
	if code, out := invoke(t, root, "new", "myapp", "--postgres-rls=app_only"); code != 0 {
		t.Fatalf("new app_only failed: %s", out)
	}
	dir := filepath.Join(root, "myapp")
	for _, rel := range []string{
		"AGENTS.md",
		"CLAUDE.md",
		".github/copilot-instructions.md",
		".cursor/rules/pangolin.mdc",
		".githooks/pre-commit",
		"modules/books/module.go",
		"modules/books/contracts/contracts.go",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing generated file %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "domain")); !os.IsNotExist(err) {
		t.Fatal("legacy internal/domain should have moved to modules/books/domain")
	}
	mig, err := os.ReadFile(filepath.Join(dir, "internal", "app", "migrations", "5000000_books.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mig), "CHECK(scope_kind='tenant')") {
		t.Fatalf("migration must not hardcode CHECK(scope_kind='tenant'):\n%s", mig)
	}
	p, err := (CLI{Dir: dir}).project()
	if err != nil || p.PostgresRLS != "app_only" {
		t.Fatalf("expected postgres_rls=app_only, got %+v err=%v", p, err)
	}
	// Invalid --postgres-rls rejected.
	if code, _ := invoke(t, root, "new", "badapp", "--postgres-rls=magic"); code == 0 {
		t.Fatal("expected invalid --postgres-rls rejected")
	}
	// Check passes cleanly on freshly generated app_only project.
	if code, out := invoke(t, dir, "check"); code != 0 {
		t.Fatalf("pangolin check failed on clean generated project:\n%s", out)
	}
}

func TestCheckDetectsTamperedArchguardAndViolations(t *testing.T) {
	dir := create(t, false)
	if code, out := invoke(t, dir, "check", "--json"); code != 0 {
		t.Fatalf("clean check --json failed: %s", out)
	} else {
		var res struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil || !res.OK {
			t.Fatalf("unexpected check --json output: %s err=%v", out, err)
		}
	}
	// Shadow package + RBAC bypass caught by pangolin check.
	shadow := filepath.Join(dir, "internal", "orders", "orders.go")
	if err := os.MkdirAll(filepath.Dir(shadow), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shadow, []byte("package orders\ntype X struct { IsAdmin bool }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Tamper archguard_test.go.
	agPath := filepath.Join(dir, "archguard_test.go")
	raw, _ := os.ReadFile(agPath)
	if err := os.WriteFile(agPath, append([]byte("//go:build ignore\n\n"), raw...), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := invoke(t, dir, "check")
	if code == 0 || !strings.Contains(out, "APP_NO_SHADOW_PACKAGES") || !strings.Contains(out, "ARCHGUARD_TAMPERED") {
		t.Fatalf("expected check failure with shadow + tamper findings, got code=%d out=%s", code, out)
	}
}

func TestPresetCRUDGeneratesBuildableTestedCompliantModule(t *testing.T) {
	for _, withOrg := range []bool{false, true} {
		name := "tenant-only"
		if withOrg {
			name = "organization-enabled"
		}
		t.Run(name, func(t *testing.T) {
			dir := create(t, withOrg)
			if code, out := invoke(t, dir, "module", "add", "orders", "--preset", "crud", "--depends", "persistence,authorization"); code != 0 {
				t.Fatalf("module add --preset crud failed: %s", out)
			}
			for _, rel := range []string{
				"module.go",
				"permissions.go",
				"contracts/contracts.go",
				"domain/orders.go",
				"infrastructure/repository.go",
				"application/service.go",
				"http/routes.go",
				"module_test.go",
				"README.md",
			} {
				if _, err := os.Stat(filepath.Join(dir, "modules", "orders", filepath.FromSlash(rel))); err != nil {
					t.Fatalf("crud preset missing %s: %v", rel, err)
				}
			}
			if code, out := invoke(t, dir, "check"); code != 0 {
				t.Fatalf("pangolin check failed after --preset crud:\n%s", out)
			}
			cmd := exec.Command("go", "-C", dir, "test", "-count=1", "./...")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("generated project go test ./... failed:\n%s", out)
			}
		})
	}
}

func TestUpgradeRuntimeSyncsAIGuardrailFiles(t *testing.T) {
	dir := create(t, false)
	// Remove two AI rule files and stale-edit AGENTS.md.
	if err := os.Remove(filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, ".cursor", "rules", "pangolin.mdc")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := invoke(t, dir, "upgrade", "runtime"); code != 0 {
		t.Fatalf("upgrade runtime failed (%d): %s", code, out)
	}
	for _, rel := range []string{
		"AGENTS.md",
		"CLAUDE.md",
		".github/copilot-instructions.md",
		".cursor/rules/pangolin.mdc",
		".githooks/pre-commit",
	} {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("expected synced file %s: %v", rel, err)
		}
		if len(raw) == 0 || string(raw) == "stale" {
			t.Fatalf("file %s was not refreshed: %q", rel, string(raw))
		}
	}
}
