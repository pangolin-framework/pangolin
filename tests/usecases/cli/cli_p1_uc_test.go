package cli_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SnapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

func TestUC_CLI_04_ModuleAddRealtimeBuildsCleanly(t *testing.T) {
	bin, root := pangolinCLI(t)

	t.Run("happy-module-add-realtime-service-preset-builds-and-tests", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "rtmodapp", "--template", "modular-monolith", "--realtime"); code != 0 {
			t.Fatalf("pangolin new --realtime failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "rtmodapp")
		if code, out := runCLI(t, bin, appDir, "module", "add", "notices", "--depends", "realtime", "--preset", "service"); code != 0 {
			t.Fatalf("module add notices failed (%d): %s", code, out)
		}
		modBytes, err := os.ReadFile(filepath.Join(appDir, "modules", "notices", "module.go"))
		if err != nil || !strings.Contains(string(modBytes), "github.com/pangolin-framework/pangolin/modules/realtime") {
			t.Fatalf("notices/module.go missing realtime dependency (%v): %s", err, string(modBytes))
		}
		if bCode, bOut := runGoInScaffold(t, root, appDir, "build", "./..."); bCode != 0 {
			t.Fatalf("go build ./... failed (%d): %s", bCode, bOut)
		}
		if tCode, tOut := runGoInScaffold(t, root, appDir, "test", "./..."); tCode != 0 {
			t.Fatalf("go test ./... failed (%d): %s", tCode, tOut)
		}
	})

	t.Run("negative-unknown-dependency-and-unsupported-crud-preset-rejected", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "negmodapp", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "negmodapp")
		if code, _ := runCLI(t, bin, appDir, "module", "add", "badmod", "--depends", "missing_dep"); code == 0 {
			t.Fatal("expected unknown dependency to exit non-zero")
		}
		if code, _ := runCLI(t, bin, appDir, "module", "add", "crudmod", "--preset", "crud"); code == 0 {
			t.Fatal("expected unsupported crud preset to exit non-zero")
		}
	})

	t.Run("boundary-skeleton-module-and-duplicate-module-rejected", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "skelapp", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "skelapp")
		if code, out := runCLI(t, bin, appDir, "module", "add", "billing", "--depends", "persistence,authorization"); code != 0 {
			t.Fatalf("module add skeleton failed (%d): %s", code, out)
		}
		if code, _ := runCLI(t, bin, appDir, "module", "add", "billing"); code == 0 {
			t.Fatal("expected duplicate module add to exit non-zero")
		}
		if bCode, bOut := runGoInScaffold(t, root, appDir, "build", "./..."); bCode != 0 {
			t.Fatalf("go build ./... failed (%d): %s", bCode, bOut)
		}
	})
}

func TestUC_CLI_05_MigrateAndDoctorOnSQLite(t *testing.T) {
	bin, root := pangolinCLI(t)

	t.Run("happy-migrate-create-and-doctor-static-report-pass", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "migapp", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "migapp")
		// Ensure offline go build -mod=readonly resolves local framework worktree.
		goModPath := filepath.Join(appDir, "go.mod")
		if b, err := os.ReadFile(goModPath); err == nil && !strings.Contains(string(b), "replace github.com/pangolin-framework/pangolin") {
			_ = os.WriteFile(goModPath, append(b, []byte("\nreplace github.com/pangolin-framework/pangolin => "+filepath.ToSlash(root)+"\n")...), 0o644)
		}
		if code, out := runCLI(t, bin, appDir, "migrate", "create", "add_books_index", "--module", "bookstore"); code != 0 {
			t.Fatalf("migrate create failed (%d): %s", code, out)
		}
		if _, err := os.Stat(filepath.Join(appDir, "modules", "bookstore", "migrations", "5000001_add_books_index.sql")); err != nil {
			t.Fatalf("expected created migration file: %v", err)
		}
		code, out := runCLI(t, bin, appDir, "doctor")
		if code != 0 {
			t.Fatalf("doctor static failed (%d): %s", code, out)
		}
		for _, want := range []string{"[PASS] project files", "[PASS] runtime manifest", "[PASS] go build ./..."} {
			if !strings.Contains(out, want) {
				t.Fatalf("doctor output missing %q:\n%s", want, out)
			}
		}
	})

	// DEFECT(UC-CLI-05): internal/scaffold/cli.go hardcodes sql.Open("pgx", dsn) and pangolin.goose_db_version, so migrate status fails on real SQLite DBs.
	t.Run("happy-migrate-status-reports-applied-sqlite-migrations", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "sqstatus", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "sqstatus")
		dbPath := filepath.Join(t.TempDir(), "uc.db")
		res, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: 4, Key: "cli-05-sqlite"})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = res.Pool().Close() })
		env := &ucharness.Env{Engine: ucharness.SQLite, DB: res.Pool(), Dialect: res.Dialect(), Resource: res, TargetDSN: dbPath}
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))

		t.Setenv("PANGOLIN_MIGRATION_DSN", dbPath)
		code, out := runCLI(t, bin, appDir, "migrate", "status")
		if code != 0 || !strings.Contains(out, "applied=true") {
			t.Fatalf("migrate status on SQLite failed (%d): %s", code, out)
		}
	})

	t.Run("negative-missing-migration-dsn-and-doctor-outside-project-fail", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "negmig", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "negmig")
		t.Setenv("PANGOLIN_MIGRATION_DSN", "")
		if code, _ := runCLI(t, bin, appDir, "migrate", "status"); code == 0 {
			t.Fatal("expected migrate status without PANGOLIN_MIGRATION_DSN to exit non-zero")
		}
		if code, _ := runCLI(t, bin, t.TempDir(), "doctor"); code == 0 {
			t.Fatal("expected doctor outside project to exit non-zero")
		}
	})

	t.Run("boundary-duplicate-migration-name-rejected", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "dupmig", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "dupmig")
		if code, out := runCLI(t, bin, appDir, "migrate", "create", "init_extra", "--module", "bookstore"); code != 0 {
			t.Fatalf("first migrate create failed (%d): %s", code, out)
		}
		if code, _ := runCLI(t, bin, appDir, "migrate", "create", "init_extra", "--module", "bookstore"); code == 0 {
			t.Fatal("expected duplicate migration name to exit non-zero")
		}
	})
}

func TestUC_CLI_06_OpenAPIExportAndUpgradeDryRunNoMutation(t *testing.T) {
	bin, _ := pangolinCLI(t)

	t.Run("happy-openapi-export-valid-json-and-upgrade-dry-run-leaves-tree-unchanged", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "upgapp", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "upgapp")

		if code, out := runCLI(t, bin, appDir, "generate", "openapi"); code != 0 {
			t.Fatalf("generate openapi failed (%d): %s", code, out)
		}
		raw, err := os.ReadFile(filepath.Join(appDir, "openapi.json"))
		if err != nil {
			t.Fatalf("read openapi.json: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil || doc["openapi"] == nil {
			t.Fatalf("invalid openapi.json (%v): %s", err, string(raw))
		}

		before := p1SnapshotTree(t, appDir)
		code, out := runCLI(t, bin, appDir, "upgrade", "--dry-run")
		if code != 0 {
			t.Fatalf("upgrade --dry-run failed (%d): %s", code, out)
		}
		for _, want := range []string{"current version:", "target version:", "api inventory:"} {
			if !strings.Contains(out, want) {
				t.Fatalf("upgrade --dry-run missing %q:\n%s", want, out)
			}
		}
		after := p1SnapshotTree(t, appDir)
		if len(before) != len(after) {
			t.Fatalf("upgrade --dry-run changed file count %d -> %d", len(before), len(after))
		}
		for k, v := range before {
			if after[k] != v {
				t.Fatalf("upgrade --dry-run mutated %s", k)
			}
		}
	})

	t.Run("negative-modified-openapi-and-missing-manifest-upgrade-rejected", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "negupg", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "negupg")
		oapiPath := filepath.Join(appDir, "openapi.json")
		if err := os.WriteFile(oapiPath, []byte(`{"custom":true}`), 0o644); err != nil {
			t.Fatalf("write custom openapi.json: %v", err)
		}
		if code, _ := runCLI(t, bin, appDir, "generate", "openapi"); code == 0 {
			t.Fatal("expected generate openapi to refuse overwriting modified openapi.json")
		}
		if got, _ := os.ReadFile(oapiPath); string(got) != `{"custom":true}` {
			t.Fatalf("modified openapi.json overwritten: %q", string(got))
		}
		_ = os.Remove(filepath.Join(appDir, "runtime-manifest.json"))
		if code, _ := runCLI(t, bin, appDir, "upgrade", "--dry-run"); code == 0 {
			t.Fatal("expected upgrade --dry-run without runtime-manifest.json to fail")
		}
	})

	t.Run("boundary-idempotent-openapi-and-upgrade-plan-outside-project", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "bndupg", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "bndupg")
		if code, out := runCLI(t, bin, appDir, "generate", "openapi"); code != 0 {
			t.Fatalf("first openapi failed (%d): %s", code, out)
		}
		if code, out := runCLI(t, bin, appDir, "generate", "openapi"); code != 0 {
			t.Fatalf("idempotent openapi failed (%d): %s", code, out)
		}
		if code, _ := runCLI(t, bin, t.TempDir(), "upgrade", "plan"); code == 0 {
			t.Fatal("expected upgrade plan outside project to exit non-zero")
		}
	})
}

func TestUC_CLI_08_SeedCommandPlanAndGuards(t *testing.T) {
	bin, _ := pangolinCLI(t)

	t.Run("happy-seed-dry-run-outputs-dag-order-and-tenants", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "seedapp", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "seedapp")
		code, out := runCLI(t, bin, appDir, "seed", "--tenant", "t1,t2", "--dry-run")
		if code != 0 {
			t.Fatalf("seed --dry-run failed (%d): %s", code, out)
		}
		for _, want := range []string{"seed plan (dry-run)", "targets: t1, t2", "module order:"} {
			if !strings.Contains(out, want) {
				t.Fatalf("seed --dry-run missing %q:\n%s", want, out)
			}
		}
		if !strings.Contains(out, "bookstore") {
			t.Fatalf("seed --dry-run missing bookstore in module order:\n%s", out)
		}
	})

	t.Run("negative-unknown-module-extra-arg-and-missing-cmd-seed-fail", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "negseed", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "negseed")
		if code, _ := runCLI(t, bin, appDir, "seed", "--module", "nonexistent", "--dry-run"); code == 0 {
			t.Fatal("expected unknown --module to fail")
		}
		if code, _ := runCLI(t, bin, appDir, "seed", "extra"); code == 0 {
			t.Fatal("expected positional arg to fail")
		}
		if code, out := runCLI(t, bin, appDir, "seed"); code == 0 || !strings.Contains(out, "cmd/seed") {
			t.Fatalf("expected missing cmd/seed error, got (%d, %s)", code, out)
		}
	})

	t.Run("boundary-empty-tenant-defaults-to-host-and-outside-project-fails", func(t *testing.T) {
		work := t.TempDir()
		if code, out := runCLI(t, bin, work, "new", "bndseed", "--template", "modular-monolith"); code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "bndseed")
		code, out := runCLI(t, bin, appDir, "seed", "--module", "bookstore", "--dry-run")
		if code != 0 || !strings.Contains(out, "targets: host") || !strings.Contains(out, "module order: bookstore") {
			t.Fatalf("seed default tenant = (%d, %s)", code, out)
		}
		if code, _ := runCLI(t, bin, t.TempDir(), "seed", "--dry-run"); code == 0 {
			t.Fatal("expected seed outside project to exit non-zero")
		}
	})
}
