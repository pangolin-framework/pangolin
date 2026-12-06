package scaffold

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type stubHTTPDoer struct {
	fn func(*http.Request) (*http.Response, error)
}

func (s stubHTTPDoer) Do(req *http.Request) (*http.Response, error) {
	return s.fn(req)
}

func tryCreateSymlink(t *testing.T, target, link string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		// Windows without Developer Mode may forbid creating symlinks; fall back cleanly.
		return false
	}
	return true
}

func TestUpgradeRuntimeBackupSafetyAndRenameTracking(t *testing.T) {
	t.Run("rejects unsafe .pangolin-backup file or symlink before backup creation", func(t *testing.T) {
		// Case 1: .pangolin-backup is a regular file (always rejected on all OSes).
		dir := create(t, false)
		backupPath := filepath.Join(dir, ".pangolin-backup")
		if err := os.WriteFile(backupPath, []byte("not-a-dir"), 0644); err != nil {
			t.Fatal(err)
		}
		if code, out := invoke(t, dir, "upgrade", "runtime"); code == 0 || !strings.Contains(out, "unsafe project directory") {
			t.Fatalf("expected unsafe .pangolin-backup file to be rejected, code=%d out=%s", code, out)
		}

		// Case 2: .pangolin-backup is a symlink pointing outside the project (when OS supports symlinks).
		dir2 := create(t, false)
		outside := t.TempDir()
		if tryCreateSymlink(t, outside, filepath.Join(dir2, ".pangolin-backup")) {
			if code, out := invoke(t, dir2, "upgrade", "runtime"); code == 0 || !strings.Contains(out, "unsafe project directory") {
				t.Fatalf("expected symlinked .pangolin-backup to be rejected, code=%d out=%s", code, out)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("upgrade wrote through symlinked .pangolin-backup: %v", entries)
			}
		}
	})

	t.Run("step 1 rename failure returns immediately without destroying framework or touching manifest/pangolin", func(t *testing.T) {
		dir := create(t, false)
		origFrameworkMod, err := os.ReadFile(filepath.Join(dir, "framework", "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		origManifest, err := os.ReadFile(filepath.Join(dir, "runtime-manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		origProject, err := os.ReadFile(filepath.Join(dir, "pangolin.json"))
		if err != nil {
			t.Fatal(err)
		}

		origRename := upgradeRename
		defer func() { upgradeRename = origRename }()

		injected := errors.New("step1 framework rename blocked")
		calls := 0
		upgradeRename = func(oldpath, newpath string) error {
			calls++
			if calls == 1 {
				return injected
			}
			return origRename(oldpath, newpath)
		}

		var out, errBuf bytes.Buffer
		err = (CLI{Dir: dir, Out: &out, Err: &errBuf}).upgradeRuntime(context.Background())
		if !errors.Is(err, injected) {
			t.Fatalf("expected injected step-1 error, got %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected step-1 failure to return immediately without extra renames, calls=%d", calls)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "framework", "go.mod")); err != nil || string(got) != string(origFrameworkMod) {
			t.Fatalf("framework/go.mod corrupted after step-1 failure: err=%v", err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "runtime-manifest.json")); err != nil || string(got) != string(origManifest) {
			t.Fatalf("runtime-manifest.json corrupted after step-1 failure: err=%v", err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "pangolin.json")); err != nil || string(got) != string(origProject) {
			t.Fatalf("pangolin.json corrupted after step-1 failure: err=%v", err)
		}
	})

	t.Run("partial rename failures at steps 2..6 and post-install verify rollback cleanly", func(t *testing.T) {
		for failStep := 2; failStep <= 6; failStep++ {
			dir := create(t, false)
			origProject, err := os.ReadFile(filepath.Join(dir, "pangolin.json"))
			if err != nil {
				t.Fatal(err)
			}
			origManifest, err := os.ReadFile(filepath.Join(dir, "runtime-manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			origVersion, err := os.ReadFile(filepath.Join(dir, "framework", "VERSION"))
			if err != nil {
				t.Fatal(err)
			}

			origRename := upgradeRename
			injected := errors.New("injected rename error")
			step := 0
			upgradeRename = func(oldpath, newpath string) error {
				step++
				if step == failStep {
					return injected
				}
				return origRename(oldpath, newpath)
			}
			err = (CLI{Dir: dir, Out: io.Discard, Err: io.Discard}).upgradeRuntime(context.Background())
			upgradeRename = origRename

			if !errors.Is(err, injected) {
				t.Fatalf("failStep=%d: expected injected error, got %v", failStep, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "pangolin.json")); err != nil || string(got) != string(origProject) {
				t.Fatalf("failStep=%d: pangolin.json not preserved: err=%v", failStep, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "runtime-manifest.json")); err != nil || string(got) != string(origManifest) {
				t.Fatalf("failStep=%d: runtime-manifest.json not preserved: err=%v", failStep, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "framework", "VERSION")); err != nil || string(got) != string(origVersion) {
				t.Fatalf("failStep=%d: framework/VERSION not preserved: err=%v", failStep, err)
			}
		}

		// Step 6 succeeds, then corrupt installed framework/VERSION before verify check triggers rollback.
		dir := create(t, false)
		origVersion, err := os.ReadFile(filepath.Join(dir, "framework", "VERSION"))
		if err != nil {
			t.Fatal(err)
		}
		origRename := upgradeRename
		step := 0
		upgradeRename = func(oldpath, newpath string) error {
			step++
			if err := origRename(oldpath, newpath); err != nil {
				return err
			}
			if step == 6 {
				_ = os.WriteFile(filepath.Join(dir, "framework", "VERSION"), []byte("corrupted\n"), 0644)
			}
			return nil
		}
		err = (CLI{Dir: dir, Out: io.Discard, Err: io.Discard}).upgradeRuntime(context.Background())
		upgradeRename = origRename
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("expected post-install checksum mismatch error, got %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "framework", "VERSION")); err != nil || string(got) != string(origVersion) {
			t.Fatalf("post-install verify rollback did not restore framework/VERSION: err=%v got=%q", err, got)
		}

		// Rollback rename failure falls back to backup copy and reports joined rollback error.
		dir2 := create(t, false)
		origRename = upgradeRename
		step = 0
		rollbackFail := errors.New("rollback rename fail")
		upgradeRename = func(oldpath, newpath string) error {
			step++
			if step == 4 {
				return errors.New("step4 fail")
			}
			if step >= 5 {
				return rollbackFail
			}
			return origRename(oldpath, newpath)
		}
		err = (CLI{Dir: dir2, Out: io.Discard, Err: io.Discard}).upgradeRuntime(context.Background())
		upgradeRename = origRename
		if !errors.Is(err, rollbackFail) {
			t.Fatalf("expected rollback rename error joined, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(dir2, "framework", "VERSION")); statErr != nil {
			t.Fatalf("backup copy fallback failed to restore framework: %v", statErr)
		}
	})

	t.Run("timestampBackupName handles suffix collision and concurrent upgradeRuntime serializes cleanly", func(t *testing.T) {
		dir := create(t, false)
		c := CLI{Dir: dir, Out: io.Discard, Err: io.Discard}
		name1, path1, err := c.timestampBackupName()
		if err != nil {
			t.Fatal(err)
		}
		name2, path2, err := c.timestampBackupName()
		if err != nil {
			t.Fatal(err)
		}
		if name1 == name2 || path1 == path2 {
			t.Fatalf("expected distinct backup names on same-second collision: %q vs %q", name1, name2)
		}

		// Concurrent barrier test on upgradeRuntime: at least one succeeds and others either succeed or hit lock cleanly,
		// leaving project files completely intact.
		dirConc := create(t, false)
		const workers = 4
		start := make(chan struct{})
		var wg sync.WaitGroup
		var succeeded atomic.Int32
		var locked atomic.Int32
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := (CLI{Dir: dirConc, Out: io.Discard, Err: io.Discard}).upgradeRuntime(context.Background())
				if err == nil {
					succeeded.Add(1)
				} else if strings.Contains(err.Error(), "already in progress") {
					locked.Add(1)
				} else {
					t.Errorf("unexpected concurrent upgradeRuntime error: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if succeeded.Load() < 1 {
			t.Fatalf("expected at least 1 concurrent upgradeRuntime to succeed, succeeded=%d locked=%d", succeeded.Load(), locked.Load())
		}
		if _, err := (CLI{Dir: dirConc}).project(); err != nil {
			t.Fatalf("project corrupted after concurrent upgradeRuntime: %v", err)
		}
	})
}

func TestCheckRuntimeManifestHardening(t *testing.T) {
	t.Run("rejects unsafe framework dir, non-regular manifest, unsafe paths, and symlinked entries", func(t *testing.T) {
		dir := create(t, false)
		c := CLI{Dir: dir}
		p, err := c.project()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.checkRuntimeManifest(p); err != nil {
			t.Fatalf("valid manifest failed: %v", err)
		}

		// Non-regular runtime-manifest.json (directory instead of file).
		dirBadManifest := create(t, false)
		manifestPath := filepath.Join(dirBadManifest, "runtime-manifest.json")
		if err := os.Remove(manifestPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(manifestPath, 0755); err != nil {
			t.Fatal(err)
		}
		if err := (CLI{Dir: dirBadManifest}).checkRuntimeManifest(p); err == nil {
			t.Fatal("directory runtime-manifest.json accepted")
		}

		// Bad framework/go.mod content.
		dirBadMod := create(t, false)
		if err := os.WriteFile(filepath.Join(dirBadMod, "framework", "go.mod"), []byte("module wrong/mod\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := (CLI{Dir: dirBadMod}).checkRuntimeManifest(p); err == nil {
			t.Fatal("wrong framework/go.mod accepted")
		}

		// Empty / invalid JSON manifest.
		dirEmptyManifest := create(t, false)
		if err := os.WriteFile(filepath.Join(dirEmptyManifest, "runtime-manifest.json"), []byte(`{}`), 0644); err != nil {
			t.Fatal(err)
		}
		if err := (CLI{Dir: dirEmptyManifest}).checkRuntimeManifest(p); err == nil {
			t.Fatal("empty manifest accepted")
		}

		// Unsafe backslash or traversal path in manifest.
		dirBadPath := create(t, false)
		writeUpgradeManifest(t, filepath.Join(dirBadPath, "runtime-manifest.json"), map[string]string{
			`framework\go.mod`: strings.Repeat("a", 64),
		})
		if err := (CLI{Dir: dirBadPath}).checkRuntimeManifest(p); err == nil {
			t.Fatal("backslash manifest path accepted")
		}

		// Checksum mismatch and directory entry at manifest path.
		dirMismatch := create(t, false)
		writeUpgradeManifest(t, filepath.Join(dirMismatch, "runtime-manifest.json"), map[string]string{
			"framework/VERSION": strings.Repeat("0", 64),
		})
		if err := (CLI{Dir: dirMismatch}).checkRuntimeManifest(p); err == nil {
			t.Fatal("checksum mismatch accepted")
		}
		if err := os.Remove(filepath.Join(dirMismatch, "framework", "VERSION")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dirMismatch, "framework", "VERSION"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := (CLI{Dir: dirMismatch}).checkRuntimeManifest(p); err == nil {
			t.Fatal("directory at manifest entry path accepted")
		}

		// Non-directory framework path.
		dirFileFW := create(t, false)
		if err := os.RemoveAll(filepath.Join(dirFileFW, "framework")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dirFileFW, "framework"), []byte("file"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := (CLI{Dir: dirFileFW}).checkRuntimeManifest(p); err == nil {
			t.Fatal("regular file framework accepted")
		}

		// Symlink checks when OS allows symlink creation.
		dirSym := create(t, false)
		outside := t.TempDir()
		extFile := filepath.Join(outside, "ext.txt")
		if err := os.WriteFile(extFile, []byte("secret"), 0644); err != nil {
			t.Fatal(err)
		}
		symPath := filepath.Join(dirSym, "framework", "sym.txt")
		if tryCreateSymlink(t, extFile, symPath) {
			writeUpgradeManifest(t, filepath.Join(dirSym, "runtime-manifest.json"), map[string]string{
				"framework/sym.txt": upgradeDigest([]byte("secret")),
			})
			if err := (CLI{Dir: dirSym}).checkRuntimeManifest(p); err == nil {
				t.Fatal("symlinked manifest entry file accepted")
			}
		}

		dirSymSub := create(t, false)
		if tryCreateSymlink(t, outside, filepath.Join(dirSymSub, "framework", "linked")) {
			writeUpgradeManifest(t, filepath.Join(dirSymSub, "runtime-manifest.json"), map[string]string{
				"framework/linked/ext.txt": upgradeDigest([]byte("secret")),
			})
			if err := (CLI{Dir: dirSymSub}).checkRuntimeManifest(p); err == nil {
				t.Fatal("manifest entry inside symlinked directory accepted")
			}
		}

		dirSymManifest := create(t, false)
		origRaw, err := os.ReadFile(filepath.Join(dirSymManifest, "runtime-manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		extManifest := filepath.Join(outside, "runtime-manifest.json")
		if err := os.WriteFile(extManifest, origRaw, 0644); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(dirSymManifest, "runtime-manifest.json"))
		if tryCreateSymlink(t, extManifest, filepath.Join(dirSymManifest, "runtime-manifest.json")) {
			if err := (CLI{Dir: dirSymManifest}).checkRuntimeManifest(p); err == nil {
				t.Fatal("symlinked runtime-manifest.json accepted")
			}
		}
	})
}

func TestRegistryOrganizationProfileGatingAndMigrationNamePrefix(t *testing.T) {
	t.Run("registryBytes includes user organization module in tenant-only and skips built-in in organization-enabled", func(t *testing.T) {
		tenantProj := Project{
			Name:    "shop",
			Version: Version,
			Profile: "tenant-only",
			Modules: map[string][]string{
				"persistence":   {},
				"authorization": {},
				"bookstore":     {"persistence", "authorization"},
				"organization":  {"persistence"},
			},
		}
		rawTenant, err := registryBytes(tenantProj)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawTenant), `m_organization "example.com/shop/modules/organization"`) ||
			!strings.Contains(string(rawTenant), `module.Of[m_organization.Module]()`) {
			t.Fatalf("tenant-only user module named organization was wrongly skipped:\n%s", rawTenant)
		}

		orgProj := Project{
			Name:    "shop",
			Version: Version,
			Profile: "organization-enabled",
			Modules: map[string][]string{
				"persistence":   {},
				"authorization": {},
				"bookstore":     {"persistence", "authorization"},
				"organization":  {"persistence", "authorization"},
			},
		}
		rawOrg, err := registryBytes(orgProj)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawOrg), `m_organization`) {
			t.Fatalf("organization-enabled built-in organization module should be skipped:\n%s", rawOrg)
		}

		// End-to-end: add user module named "organization" in tenant-only project, then add a module depending on it.
		dir := create(t, false)
		if code, out := invoke(t, dir, "module", "add", "organization", "--depends", "persistence"); code != 0 {
			t.Fatalf("failed to add custom organization module in tenant-only project: %s", out)
		}
		regRaw, err := os.ReadFile(filepath.Join(dir, "modules", "registry.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(regRaw), `module.Of[m_organization.Module]()`) {
			t.Fatalf("registry.go missing user organization module:\n%s", regRaw)
		}
		if code, out := invoke(t, dir, "module", "add", "billing", "--depends", "organization", "--preset", "service"); code != 0 {
			t.Fatalf("failed to add billing depending on user organization module: %s", out)
		}
		billingMod, err := os.ReadFile(filepath.Join(dir, "modules", "billing", "module.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(billingMod), `m_organization "example.com/bookstore/modules/organization"`) {
			t.Fatalf("billing service preset did not import user organization module:\n%s", billingMod)
		}
		if code, out := invoke(t, dir, "module", "add", "invoicing", "--depends", "organization"); code != 0 {
			t.Fatalf("failed to add skeleton invoicing depending on user organization module: %s", out)
		}
		invMod, err := os.ReadFile(filepath.Join(dir, "modules", "invoicing", "module.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(invMod), `m_organization "example.com/bookstore/modules/organization"`) {
			t.Fatalf("invoicing skeleton did not import user organization module:\n%s", invMod)
		}

		// Also cover organization-enabled project service preset + skeleton depending on built-in organization & realtime.
		dirOrg := t.TempDir()
		if code, out := invoke(t, dirOrg, "new", "shop", "--with", "organization", "--realtime"); code != 0 {
			t.Fatal(out)
		}
		orgDir := filepath.Join(dirOrg, "shop")
		if code, out := invoke(t, orgDir, "module", "add", "auditlog", "--depends", "organization,realtime", "--preset", "service"); code != 0 {
			t.Fatalf("failed adding service preset with organization+realtime: %s", out)
		}
		if code, out := invoke(t, orgDir, "module", "add", "reports", "--depends", "organization"); code != 0 {
			t.Fatalf("failed adding skeleton with built-in organization: %s", out)
		}
	})

	t.Run("createMigration strips leading digits_ prefix before comparing names", func(t *testing.T) {
		dir := create(t, false)
		migDir := filepath.Join(dir, "modules", "bookstore", "migrations")
		if err := os.MkdirAll(migDir, 0755); err != nil {
			t.Fatal(err)
		}
		// Existing migration with suffix "_orders.sql" whose actual name is "create_orders".
		if err := os.WriteFile(filepath.Join(migDir, "5000001_create_orders.sql"), []byte("-- +goose Up\nSELECT 1;\n"), 0644); err != nil {
			t.Fatal(err)
		}
		// Non-migration files should be ignored cleanly.
		if err := os.WriteFile(filepath.Join(migDir, "README.md"), []byte("notes\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(migDir, "abc_orders.sql"), []byte("-- non-numeric prefix\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(migDir, "_orders.sql"), []byte("-- empty prefix\n"), 0644); err != nil {
			t.Fatal(err)
		}

		// Creating "orders" must SUCCEED because "create_orders" != "orders".
		if code, out := invoke(t, dir, "migrate", "create", "orders", "--module", "bookstore"); code != 0 {
			t.Fatalf("false suffix collision rejected valid migration 'orders': code=%d out=%s", code, out)
		}
		// Creating "orders" a second time must FAIL as genuine duplicate.
		if code, out := invoke(t, dir, "migrate", "create", "orders", "--module", "bookstore"); code == 0 || !strings.Contains(out, "already exists") {
			t.Fatalf("duplicate migration 'orders' was not rejected: code=%d out=%s", code, out)
		}
		// Creating "create_orders" must FAIL as genuine duplicate.
		if code, out := invoke(t, dir, "migrate", "create", "create_orders", "--module", "bookstore"); code == 0 || !strings.Contains(out, "already exists") {
			t.Fatalf("duplicate migration 'create_orders' was not rejected: code=%d out=%s", code, out)
		}

		// Unit check for migrationEntryName edge cases.
		for filename, want := range map[string]string{
			"5000001_orders.sql":        "orders",
			"5000002_create_orders.sql": "create_orders",
			"0_init.sql":                "init",
		} {
			got, ok := migrationEntryName(filename)
			if !ok || got != want {
				t.Fatalf("migrationEntryName(%q) = (%q, %v), want (%q, true)", filename, got, ok, want)
			}
		}
		for _, bad := range []string{"README.md", "orders.sql", "_orders.sql", "12a_orders.sql"} {
			if got, ok := migrationEntryName(bad); ok {
				t.Fatalf("migrationEntryName(%q) = (%q, true), want false", bad, got)
			}
		}
	})
}

func TestSeedUsesProjectValidationAndEdgeCases(t *testing.T) {
	t.Run("rejects invalid version, invalid profile, missing modules, and symlink pangolin.json", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			json string
		}{
			{"stale version", `{"name":"demo","version":"0.0.1","profile":"tenant-only","modules":{"persistence":[]}}`},
			{"invalid profile", `{"name":"demo","version":"` + Version + `","profile":"custom","modules":{"persistence":[]}}`},
			{"missing modules", `{"name":"demo","version":"` + Version + `","profile":"tenant-only"}`},
			{"invalid module name", `{"name":"demo","version":"` + Version + `","profile":"tenant-only","modules":{"BAD-NAME":[]}}`},
			{"module cycle", `{"name":"demo","version":"` + Version + `","profile":"tenant-only","modules":{"a":["b"],"b":["a"]}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "pangolin.json"), []byte(tc.json), 0644); err != nil {
					t.Fatal(err)
				}
				if code, out := invoke(t, dir, "seed", "--dry-run"); code == 0 {
					t.Fatalf("%s: expected seed to reject invalid pangolin.json, got: %s", tc.name, out)
				}
			})
		}

		// Symlinked pangolin.json rejected.
		dir := t.TempDir()
		outside := t.TempDir()
		extProj := filepath.Join(outside, "pangolin.json")
		validJSON := `{"name":"demo","version":"` + Version + `","profile":"tenant-only","modules":{"persistence":[]}}`
		if err := os.WriteFile(extProj, []byte(validJSON), 0644); err != nil {
			t.Fatal(err)
		}
		if tryCreateSymlink(t, extProj, filepath.Join(dir, "pangolin.json")) {
			if code, out := invoke(t, dir, "seed", "--dry-run"); code == 0 {
				t.Fatalf("expected symlinked pangolin.json to be rejected, got: %s", out)
			}
		}
	})

	t.Run("seed errors, missing cmd/seed, unsafe cmd/seed, and parseTenantList", func(t *testing.T) {
		dir := create(t, false)
		if code, _ := invoke(t, dir, "seed", "extra"); code == 0 {
			t.Fatal("positional arg accepted by seed")
		}
		if code, _ := invoke(t, dir, "seed", "--unknown"); code == 0 {
			t.Fatal("unknown flag accepted by seed")
		}
		if code, _ := invoke(t, dir, "seed", "--module", "nonexistent", "--dry-run"); code == 0 {
			t.Fatal("unknown --module accepted by seed")
		}
		if code, out := invoke(t, dir, "seed", "--module", "bookstore", "--dry-run"); code != 0 || !strings.Contains(out, "module order: bookstore") {
			t.Fatalf("valid --module dry-run failed: code=%d out=%s", code, out)
		}
		// Missing cmd/seed directory.
		if code, out := invoke(t, dir, "seed"); code == 0 || !strings.Contains(out, "missing seed entrypoint") {
			t.Fatalf("expected missing cmd/seed error, code=%d out=%s", code, out)
		}
		// Unsafe cmd/seed (regular file instead of directory).
		if err := os.MkdirAll(filepath.Join(dir, "cmd"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmd", "seed"), []byte("file"), 0644); err != nil {
			t.Fatal(err)
		}
		if code, out := invoke(t, dir, "seed"); code == 0 || !strings.Contains(out, "unsafe seed entrypoint") {
			t.Fatalf("expected unsafe cmd/seed error, code=%d out=%s", code, out)
		}
		// Runner failure path.
		_ = os.Remove(filepath.Join(dir, "cmd", "seed"))
		if err := os.MkdirAll(filepath.Join(dir, "cmd", "seed"), 0755); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := (CLI{
			Dir: dir, Out: &out, Err: &errBuf,
			Command: func(context.Context, string, ...string) ([]byte, error) {
				return []byte("seed stderr\n"), errors.New("exit 1")
			},
		}).Run(context.Background(), []string{"seed"})
		if code == 0 || !strings.Contains(errBuf.String(), "seed execution failed") {
			t.Fatalf("expected seed execution failure, code=%d err=%s", code, errBuf.String())
		}

		// parseTenantList edge cases.
		if got := parseTenantList(""); len(got) != 1 || got[0] != "host" {
			t.Fatalf("parseTenantList('') = %v", got)
		}
		if got := parseTenantList(" , , "); len(got) != 1 || got[0] != "host" {
			t.Fatalf("parseTenantList(' , , ') = %v", got)
		}
		if got := parseTenantList(" t1 , t2 "); len(got) != 2 || got[0] != "t1" || got[1] != "t2" {
			t.Fatalf("parseTenantList(' t1 , t2 ') = %v", got)
		}
	})
}

func TestDoctorLiveAndStaticWithoutLoopbackSockets(t *testing.T) {
	dir := create(t, false)
	t.Setenv("PANGOLIN_API_URL", "http://mock.invalid")
	t.Setenv("PANGOLIN_DSN", "postgres://user:secret-dsn@mock.invalid/pangolin")
	t.Setenv("PANGOLIN_MIGRATION_DSN", "postgres://user:secret-dsn@mock.invalid/pangolin")

	// 1. Live doctor full pass using mock HTTPClient (no TCP loopback needed).
	var liveOut bytes.Buffer
	liveCLI := CLI{
		Dir: dir, Out: &liveOut, Err: &liveOut,
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name == "go" {
				return nil, nil
			}
			return []byte(`[{"Service":"app-api","State":"running"}]`), nil
		},
		PingDatabase: func(context.Context, string) error { return nil },
		ReadMigrationLedger: func(context.Context, string) ([]MigrationLedgerEntry, error) {
			return []MigrationLedgerEntry{{Version: 5000001, Applied: true}}, nil
		},
		HTTPClient: stubHTTPDoer{fn: func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		}},
	}
	if err := liveCLI.doctor(context.Background(), []string{"--live"}); err != nil {
		t.Fatalf("doctor --live failed: %v\n%s", err, liveOut.String())
	}
	for _, want := range []string{"[PASS] compose state", "[PASS] database connection", "[PASS] migration ledger", "[PASS] API /livez", "[PASS] API /readyz", "[PASS] doctor --live"} {
		if !strings.Contains(liveOut.String(), want) {
			t.Fatalf("doctor --live missing %q:\n%s", want, liveOut.String())
		}
	}

	// 2. Live doctor failure branches: missing DSNs, failed compose, non-2xx HTTP, HTTP transport error, invalid API URL, default port fallback.
	t.Setenv("PANGOLIN_DSN", "")
	t.Setenv("PANGOLIN_MIGRATION_DSN", "")
	t.Setenv("PANGOLIN_API_URL", "://bad-url")
	var failOut bytes.Buffer
	failCLI := CLI{
		Dir: dir, Out: &failOut, Err: &failOut,
		Command: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			if name == "go" {
				return nil, nil
			}
			return nil, errors.New("docker down")
		},
	}
	if err := failCLI.doctor(context.Background(), []string{"--live"}); err == nil {
		t.Fatal("expected doctor --live to fail on missing DSNs and invalid URL")
	}
	for _, want := range []string{"[FAIL] compose state", "PANGOLIN_DSN required", "PANGOLIN_MIGRATION_DSN required", "invalid API URL"} {
		if !strings.Contains(failOut.String(), want) {
			t.Fatalf("missing %q in failOut:\n%s", want, failOut.String())
		}
	}

	// 3. Transport error & HTTP 503 + DB/ledger errors + empty PANGOLIN_API_URL default port fallback.
	t.Setenv("PANGOLIN_DSN", "postgres://user:must-not-leak@mock.invalid/pangolin")
	t.Setenv("PANGOLIN_MIGRATION_DSN", "postgres://user:must-not-leak@mock.invalid/pangolin")
	t.Setenv("PANGOLIN_API_URL", "")
	t.Setenv("PANGOLIN_API_PORT", "")
	var errOut bytes.Buffer
	callNum := 0
	errCLI := CLI{
		Dir: dir, Out: &errOut, Err: &errOut,
		Command: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			if name == "go" {
				return nil, nil
			}
			return []byte(`[{"Service":"api","State":"exited"}]`), nil
		},
		PingDatabase: func(context.Context, string) error { return errors.New("db down") },
		ReadMigrationLedger: func(context.Context, string) ([]MigrationLedgerEntry, error) {
			return []MigrationLedgerEntry{{Version: 1, Applied: false}}, nil
		},
		HTTPClient: stubHTTPDoer{fn: func(req *http.Request) (*http.Response, error) {
			callNum++
			if callNum == 1 {
				return nil, errors.New("conn refused")
			}
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("nope"))}, nil
		}},
	}
	if err := errCLI.doctor(context.Background(), []string{"--live"}); err == nil {
		t.Fatal("expected doctor --live failure on 503/transport/db/ledger")
	}
	if strings.Contains(errOut.String(), "must-not-leak") {
		t.Fatalf("doctor --live leaked DSN: %s", errOut.String())
	}

	// 4. composeHasRunningAPI & composeString edge cases.
	if composeHasRunningAPI(nil) || composeHasRunningAPI([]byte("   ")) {
		t.Fatal("empty compose output accepted")
	}
	if composeHasRunningAPI([]byte(`[{"Service":"api","State":"exited"}]`)) {
		t.Fatal("exited api accepted")
	}
	if !composeHasRunningAPI([]byte("{\"SERVICE\":\"my_api\",\"STATUS\":\"Up 2m (running)\"}\n")) {
		t.Fatal("case-insensitive JSON-lines running _api rejected")
	}
	if composeHasRunningAPI([]byte(`{"SERVICE":123,"STATUS":"running"}`)) {
		t.Fatal("non-string service accepted")
	}

	// 5. doctorStatic failure paths (missing go.mod, build fails + mutates go.sum, build succeeds + mutates go.sum).
	dirMod := create(t, false)
	var staticOut bytes.Buffer
	mutatingBuildFail := CLI{
		Dir: dirMod, Out: &staticOut, Err: &staticOut,
		Command: func(context.Context, string, ...string) ([]byte, error) {
			_ = os.WriteFile(filepath.Join(dirMod, "go.sum"), []byte("mutated-on-fail\n"), 0644)
			return nil, errors.New("build fail")
		},
	}
	if _, err := mutatingBuildFail.doctorStatic(context.Background()); err == nil || !strings.Contains(err.Error(), "changed go.mod/go.sum") {
		t.Fatalf("expected go.sum mutation on build fail, got %v", err)
	}
	_ = os.Remove(filepath.Join(dirMod, "go.sum"))
	mutatingBuildOK := CLI{
		Dir: dirMod, Out: &staticOut, Err: &staticOut,
		Command: func(context.Context, string, ...string) ([]byte, error) {
			_ = os.WriteFile(filepath.Join(dirMod, "go.sum"), []byte("mutated-on-ok\n"), 0644)
			return nil, nil
		},
	}
	if _, err := mutatingBuildOK.doctorStatic(context.Background()); err == nil || !strings.Contains(err.Error(), "changed go.mod/go.sum") {
		t.Fatalf("expected go.sum mutation on build ok, got %v", err)
	}
	_ = os.Remove(filepath.Join(dirMod, "go.mod"))
	if _, err := (CLI{Dir: dirMod, Out: io.Discard, Err: io.Discard}).doctorStatic(context.Background()); err == nil {
		t.Fatal("missing go.mod accepted by doctorStatic")
	}

	// 6. Real pingDatabase / readMigrationLedger / status error paths with canceled context (no network dial hangs).
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (CLI{}).pingDatabase(canceled, "postgres://127.0.0.1:1/invalid"); err == nil {
		t.Fatal("expected pingDatabase error on canceled context")
	}
	if _, err := (CLI{}).readMigrationLedger(canceled, "postgres://127.0.0.1:1/invalid"); err == nil {
		t.Fatal("expected readMigrationLedger error on canceled context")
	}
	t.Setenv("PANGOLIN_MIGRATION_DSN", "postgres://127.0.0.1:1/invalid")
	if err := (CLI{Dir: dir, Out: io.Discard, Err: io.Discard}).status(canceled, nil); err == nil {
		t.Fatal("expected migrate status error on canceled context")
	}
}

func TestScaffoldAdditionalCoverageAndErrorPaths(t *testing.T) {
	t.Run("upgradeVerify error paths and upgrade helpers", func(t *testing.T) {
		dir := create(t, false)
		c := CLI{Dir: dir, Out: new(bytes.Buffer), Err: new(bytes.Buffer), Command: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }}
		if err := c.upgradeVerify(nil); err == nil {
			t.Fatal("nil context accepted by upgradeVerify")
		}
		// Build fail and vet fail.
		for _, failCmd := range []string{"build", "vet"} {
			fc := CLI{Dir: dir, Out: new(bytes.Buffer), Err: new(bytes.Buffer), Command: func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if len(args) > 0 && args[0] == failCmd {
					return nil, errors.New("injected " + failCmd)
				}
				return nil, nil
			}}
			if err := fc.upgradeVerify(context.Background()); err == nil || !strings.Contains(err.Error(), "go "+failCmd) {
				t.Fatalf("expected go %s failure, got %v", failCmd, err)
			}
		}

		// Missing go.mod during verify.
		dirNoMod := create(t, false)
		_ = os.Remove(filepath.Join(dirNoMod, "go.mod"))
		if err := (CLI{Dir: dirNoMod, Out: io.Discard, Err: io.Discard}).upgradeVerify(context.Background()); err == nil {
			t.Fatal("missing go.mod accepted by upgradeVerify")
		}

		// Mismatched local file vs target.
		dirLocal := create(t, false)
		_ = os.WriteFile(filepath.Join(dirLocal, "framework", "VERSION"), []byte("9.9.9\n"), 0644)
		if err := (CLI{Dir: dirLocal, Out: io.Discard, Err: io.Discard}).upgradeVerify(context.Background()); err == nil {
			t.Fatal("local/target mismatch accepted by upgradeVerify")
		}

		// Mismatched manifest checksum (same length).
		dirMan := create(t, false)
		man := readUpgradeManifest(t, filepath.Join(dirMan, "runtime-manifest.json"))
		man["framework/VERSION"] = strings.Repeat("a", 64)
		writeUpgradeManifest(t, filepath.Join(dirMan, "runtime-manifest.json"), man)
		if err := (CLI{Dir: dirMan, Out: io.Discard, Err: io.Discard}).upgradeVerify(context.Background()); err == nil {
			t.Fatal("manifest checksum mismatch accepted by upgradeVerify")
		}

		// Mismatched manifest length.
		man["framework/extra.go"] = strings.Repeat("b", 64)
		writeUpgradeManifest(t, filepath.Join(dirMan, "runtime-manifest.json"), man)
		if err := (CLI{Dir: dirMan, Out: io.Discard, Err: io.Discard}).upgradeVerify(context.Background()); err == nil {
			t.Fatal("manifest length mismatch accepted by upgradeVerify")
		}

		// Invalid digest hex & digest length in readUpgradeManifest.
		dirHex := create(t, false)
		writeUpgradeManifest(t, filepath.Join(dirHex, "runtime-manifest.json"), map[string]string{"framework/VERSION": "short"})
		if _, err := (CLI{Dir: dirHex}).readUpgradeManifest(); err == nil {
			t.Fatal("short digest accepted")
		}
		writeUpgradeManifest(t, filepath.Join(dirHex, "runtime-manifest.json"), map[string]string{"framework/VERSION": strings.Repeat("Z", 64)})
		if _, err := (CLI{Dir: dirHex}).readUpgradeManifest(); err == nil {
			t.Fatal("non-hex digest accepted")
		}
		_ = os.Remove(filepath.Join(dirHex, "runtime-manifest.json"))
		if _, err := (CLI{Dir: dirHex}).readUpgradeManifest(); err == nil {
			t.Fatal("missing manifest accepted")
		}

		// readUpgradeProject & currentFrameworkVersion fallback.
		dirNoVer := create(t, false)
		p, err := (CLI{Dir: dirNoVer}).readUpgradeProject()
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(dirNoVer, "framework", "VERSION"))
		if got := (CLI{Dir: dirNoVer}).currentFrameworkVersion(p); got != p.Version {
			t.Fatalf("expected fallback to p.Version, got %q", got)
		}
		_ = os.Remove(filepath.Join(dirNoVer, "pangolin.json"))
		if _, err := (CLI{Dir: dirNoVer}).readUpgradeProject(); err == nil {
			t.Fatal("missing pangolin.json accepted by readUpgradeProject")
		}

		// readLocalFramework error cases.
		dirNoFW := create(t, false)
		_ = os.RemoveAll(filepath.Join(dirNoFW, "framework"))
		if _, err := (CLI{Dir: dirNoFW}).readLocalFramework(); err == nil {
			t.Fatal("missing framework accepted")
		}
		_ = os.WriteFile(filepath.Join(dirNoFW, "framework"), []byte("file"), 0644)
		if _, err := (CLI{Dir: dirNoFW}).readLocalFramework(); err == nil {
			t.Fatal("file framework accepted")
		}

		// copyUpgradeDirectory & copyUpgradeFile negative cases.
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "plain.txt")
		_ = os.WriteFile(fPath, []byte("x"), 0644)
		if err := copyUpgradeDirectory(fPath, filepath.Join(tmp, "out")); err == nil {
			t.Fatal("copyUpgradeDirectory accepted regular file")
		}
		if err := copyUpgradeFile(tmp, filepath.Join(tmp, "out2")); err == nil {
			t.Fatal("copyUpgradeFile accepted directory")
		}

		// classifyThreeWay remaining branches + equalUpgradePlan + printUpgradePlan.
		if got := classifyThreeWay(false, "", true, "h", true, "h"); got != "unchanged" {
			t.Fatalf("expected unchanged, got %q", got)
		}
		if got := classifyThreeWay(false, "", true, "u", true, "t"); got != "conflict" {
			t.Fatalf("expected conflict, got %q", got)
		}
		if got := classifyThreeWay(false, "", false, "", false, ""); got != "unchanged" {
			t.Fatalf("expected unchanged, got %q", got)
		}
		planA := UpgradePlan{
			CurrentVersion: "0.5.0",
			TargetVersion:  Version,
			Revision:       "abc1234",
			Changes: []UpgradeChange{
				{Path: "framework/application/a.go", Classification: "update"},
				{Path: "framework/persistence/migrations/1_a.sql", Classification: "add"},
				{Path: "framework/platform/settings/config.go", Classification: "missing"},
				{Path: "framework/go.mod", Classification: "conflict", BaseDigest: "b", LocalDigest: "l", TargetDigest: "t"},
			},
		}
		planB := UpgradePlan{CurrentVersion: "0.5.0", TargetVersion: Version, Revision: "abc1234", Changes: []UpgradeChange{{Path: "x"}}}
		if equalUpgradePlan(planA, planB) {
			t.Fatal("different plan lengths reported equal")
		}
		planC := UpgradePlan{CurrentVersion: "0.5.0", TargetVersion: Version, Revision: "abc1234", Changes: append([]UpgradeChange(nil), planA.Changes...)}
		planC.Changes[0].Classification = "keep"
		if equalUpgradePlan(planA, planC) {
			t.Fatal("different change classification reported equal")
		}
		var planOut bytes.Buffer
		(CLI{Out: &planOut}).printUpgradePlan(planA)
		for _, want := range []string{"target build revision: abc1234", "conflicts: 1", "missing: 1", "api inventory: 2"} {
			if !strings.Contains(planOut.String(), want) {
				t.Fatalf("printUpgradePlan missing %q:\n%s", want, planOut.String())
			}
		}
		if err := (CLI{Dir: dir}).upgradeRuntime(nil); err == nil {
			t.Fatal("nil context accepted by upgradeRuntime")
		}
		if err := (CLI{Dir: dir}).upgradeRuntime(func() context.Context { ctx, c := context.WithCancel(context.Background()); c(); return ctx }()); err == nil {
			t.Fatal("canceled context accepted by upgradeRuntime")
		}
	})

	t.Run("commitStagedModule, replaceStagedRegularFile, formatGeneratedGo, and splitName error paths", func(t *testing.T) {
		if _, err := formatGeneratedGo("bad.go", []byte("package ???")); err == nil {
			t.Fatal("invalid Go syntax accepted by formatGeneratedGo")
		}
		if _, _, err := splitName(nil); err == nil {
			t.Fatal("empty splitName accepted")
		}
		if _, _, err := splitName([]string{"func"}); err == nil {
			t.Fatal("Go keyword accepted by splitName")
		}

		// replaceStagedRegularFile on directory & first rename fail.
		tmp := t.TempDir()
		if _, _, err := replaceStagedRegularFile(tmp, []byte("x")); err == nil {
			t.Fatal("directory accepted by replaceStagedRegularFile")
		}
		target := filepath.Join(tmp, "f.txt")
		_ = os.WriteFile(target, []byte("orig"), 0644)
		origStaged := stagedRename
		stagedRename = func(string, string) error { return errors.New("first rename fail") }
		if _, _, err := replaceStagedRegularFile(target, []byte("new")); err == nil {
			t.Fatal("first rename error swallowed")
		}
		stagedRename = origStaged

		// commitStagedModule rollback on pangolin.json replace failure and missing stage files.
		dir := create(t, false)
		c := CLI{Dir: dir}
		registryPath := filepath.Join(dir, "modules", "registry.go")
		projectPath := filepath.Join(dir, "pangolin.json")
		prevReg, _ := os.ReadFile(registryPath)
		prevProj, _ := os.ReadFile(projectPath)

		emptyStage := t.TempDir()
		if err := c.commitStagedModule(filepath.Join(dir, "modules", "m1"), emptyStage, registryPath, projectPath, prevReg, prevProj); err == nil {
			t.Fatal("missing stage/registry.go accepted")
		}
		_ = os.WriteFile(filepath.Join(emptyStage, "registry.go"), prevReg, 0644)
		if err := c.commitStagedModule(filepath.Join(dir, "modules", "m1"), emptyStage, registryPath, projectPath, prevReg, prevProj); err == nil {
			t.Fatal("missing stage/pangolin.json accepted")
		}
		_ = os.WriteFile(filepath.Join(emptyStage, "pangolin.json"), prevProj, 0644)
		// Stale pangolin.json check.
		if err := c.commitStagedModule(filepath.Join(dir, "modules", "m1"), emptyStage, registryPath, projectPath, prevReg, []byte("stale")); err == nil || !strings.Contains(err.Error(), "pangolin.json changed") {
			t.Fatalf("stale pangolin.json not rejected: %v", err)
		}
		// Rollback when second replaceStagedRegularFile (pangolin.json) fails.
		_ = os.MkdirAll(filepath.Join(emptyStage, "module"), 0755)
		_ = os.WriteFile(filepath.Join(emptyStage, "module", "module.go"), []byte("package m1\n"), 0644)
		renameCount := 0
		stagedRename = func(oldpath, newpath string) error {
			renameCount++
			if renameCount == 3 {
				return errors.New("pangolin replace fail")
			}
			return origStaged(oldpath, newpath)
		}
		err := c.commitStagedModule(filepath.Join(dir, "modules", "m1"), emptyStage, registryPath, projectPath, prevReg, prevProj)
		stagedRename = origStaged
		if err == nil {
			t.Fatal("expected pangolin replace failure")
		}
		if _, statErr := os.Lstat(filepath.Join(dir, "modules", "m1")); !os.IsNotExist(statErr) {
			t.Fatal("rollback did not remove staged module dir")
		}
		if gotReg, _ := os.ReadFile(registryPath); string(gotReg) != string(prevReg) {
			t.Fatal("rollback did not restore registry.go")
		}

		// Also cover upgrade runtime "keep" classification (local-only file inside framework/).
		dirKeep := create(t, false)
		keepPath := filepath.Join(dirKeep, "framework", "local_custom_note.txt")
		if err := os.WriteFile(keepPath, []byte("keep-me\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if code, out := invoke(t, dirKeep, "upgrade", "runtime"); code != 0 {
			t.Fatalf("upgrade runtime with local-only keep file failed: %s", out)
		}
		if got, err := os.ReadFile(keepPath); err != nil || string(got) != "keep-me\n" {
			t.Fatalf("local-only keep file was not preserved: err=%v got=%q", err, got)
		}

		// Also cover validatePresetDependencies empty dependency & registry edited refusal in addModule.
		dirAdd := create(t, false)
		if code, out := invoke(t, dirAdd, "module", "add", "baddep", "--depends", "persistence, "); code == 0 || !strings.Contains(out, "empty dependency") {
			t.Fatalf("empty dependency accepted: code=%d out=%s", code, out)
		}
		_ = os.WriteFile(filepath.Join(dirAdd, "modules", "registry.go"), []byte("// edited\n"), 0644)
		if code, out := invoke(t, dirAdd, "module", "add", "blocked"); code == 0 || !strings.Contains(out, "registry was edited") {
			t.Fatalf("edited registry accepted: code=%d out=%s", code, out)
		}
	})

	t.Run("sql status/ping/ledger, default exec runners, and remaining error branches", func(t *testing.T) {
		// 1. Register a pure-stdlib fake driver to cover status, pingDatabase, and readMigrationLedger success + error rows.
		var drvMu sync.Mutex
		var drvRows [][]driver.Value
		var drvRowErr error
		var drvQueryErr error
		var drvPingErr error

		openFake := func(dsn string) (*sql.DB, error) {
			if dsn == "open-error" {
				return nil, errors.New("open failed")
			}
			return sql.OpenDB(&fakeScaffoldConnector{
				mu:       &drvMu,
				rows:     &drvRows,
				rowErr:   &drvRowErr,
				queryErr: &drvQueryErr,
				pingErr:  &drvPingErr,
			}), nil
		}
		origOpen := openScaffoldSQL
		openScaffoldSQL = openFake
		defer func() { openScaffoldSQL = origOpen }()

		dir := create(t, false)
		// pingDatabase open error + ping ok + ping err.
		if err := (CLI{}).pingDatabase(context.Background(), "open-error"); err == nil {
			t.Fatal("expected pingDatabase open error")
		}
		if err := (CLI{}).pingDatabase(context.Background(), "ok"); err != nil {
			t.Fatalf("pingDatabase ok failed: %v", err)
		}
		drvPingErr = errors.New("ping fail")
		if err := (CLI{}).pingDatabase(context.Background(), "ok"); err == nil {
			t.Fatal("expected pingDatabase ping error")
		}
		drvPingErr = nil

		// readMigrationLedger open error, success, scan error, rows.Err error.
		if _, err := (CLI{}).readMigrationLedger(context.Background(), "open-error"); err == nil {
			t.Fatal("expected readMigrationLedger open error")
		}
		drvRows = [][]driver.Value{{int64(5000001), true}, {int64(5000002), false}}
		entries, err := (CLI{}).readMigrationLedger(context.Background(), "ok")
		if err != nil || len(entries) != 2 || entries[0].Version != 5000001 || !entries[0].Applied {
			t.Fatalf("readMigrationLedger = (%v, %v)", entries, err)
		}
		drvRows = [][]driver.Value{{"not-an-int", true}}
		if _, err := (CLI{}).readMigrationLedger(context.Background(), "ok"); err == nil {
			t.Fatal("expected scan error in readMigrationLedger")
		}
		drvRows = [][]driver.Value{{int64(5000001), true}}
		drvRowErr = errors.New("row iter error")
		if _, err := (CLI{}).readMigrationLedger(context.Background(), "ok"); err == nil {
			t.Fatal("expected rows.Err error in readMigrationLedger")
		}
		drvRowErr = nil

		// migrate status success, open error, scan error.
		t.Setenv("PANGOLIN_MIGRATION_DSN", "open-error")
		if err := (CLI{Dir: dir, Out: io.Discard}).status(context.Background(), nil); err == nil {
			t.Fatal("expected status open error")
		}
		t.Setenv("PANGOLIN_MIGRATION_DSN", "ok")
		var statusOut bytes.Buffer
		drvRows = [][]driver.Value{{int64(5000001), true}}
		if err := (CLI{Dir: dir, Out: &statusOut}).status(context.Background(), nil); err != nil || !strings.Contains(statusOut.String(), "5000001 applied=true") {
			t.Fatalf("status failed: err=%v out=%q", err, statusOut.String())
		}
		drvRows = [][]driver.Value{{"bad-version", true}}
		if err := (CLI{Dir: dir, Out: io.Discard}).status(context.Background(), nil); err == nil {
			t.Fatal("expected status scan error")
		}
		// status outside project.
		if err := (CLI{Dir: t.TempDir(), Out: io.Discard}).status(context.Background(), nil); err == nil {
			t.Fatal("expected status error outside project")
		}

		// 2. Default exec.Command runners (runCommand and seed without Command stub).
		if out, err := (CLI{Dir: dir}).runCommand(context.Background(), "go", "env", "GOVERSION"); err != nil || len(out) == 0 {
			t.Fatalf("default runCommand failed: err=%v out=%q", err, out)
		}
		if err := os.MkdirAll(filepath.Join(dir, "cmd", "seed"), 0755); err != nil {
			t.Fatal(err)
		}
		// Empty cmd/seed causes default `go run ./cmd/seed` runner to execute and return error quickly.
		if err := (CLI{Dir: dir, Out: io.Discard, Err: io.Discard}).seed(context.Background(), nil); err == nil {
			t.Fatal("expected empty cmd/seed default runner to fail")
		}

		// 3. Remaining cli.go, p3.go, upgrade.go small error branches.
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "file")
		_ = os.WriteFile(blocker, []byte("x"), 0644)
		if err := writeFile(filepath.Join(blocker, "child.txt"), []byte("y")); err == nil {
			t.Fatal("writeFile succeeded beneath regular file")
		}
		if err := exclusive(blocker, []byte("z")); err == nil {
			t.Fatal("exclusive overwrote existing file")
		}
		if err := (CLI{Dir: tmp}).safeDirectory("."); err != nil {
			t.Fatalf("safeDirectory('.') failed: %v", err)
		}
		if out, err := formatGeneratedGo("README.md", []byte("# hi\n")); err != nil || string(out) != "# hi\n" {
			t.Fatalf("formatGeneratedGo non-go failed: err=%v out=%q", err, out)
		}

		// addModule missing/non-regular registry.go, createMigration invalid project & unsafe dir, openapi invalid project & dir error.
		dirErr := create(t, false)
		_ = os.Remove(filepath.Join(dirErr, "modules", "registry.go"))
		if code, _ := invoke(t, dirErr, "module", "add", "m1"); code == 0 {
			t.Fatal("addModule accepted missing registry.go")
		}
		if code, _ := invoke(t, t.TempDir(), "migrate", "create", "init", "--module", "bookstore"); code == 0 {
			t.Fatal("createMigration accepted non-project dir")
		}
		_ = os.WriteFile(filepath.Join(dirErr, "modules", "bookstore"), []byte("not-a-dir"), 0644)
		if code, _ := invoke(t, dirErr, "migrate", "create", "init", "--module", "bookstore"); code == 0 {
			t.Fatal("createMigration accepted file modules/bookstore")
		}
		if code, _ := invoke(t, t.TempDir(), "generate", "openapi"); code == 0 {
			t.Fatal("openapi accepted non-project dir")
		}
		_ = os.Remove(filepath.Join(dirErr, "openapi.json"))
		if err := os.MkdirAll(filepath.Join(dirErr, "openapi.json"), 0755); err != nil {
			t.Fatal(err)
		}
		if code, _ := invoke(t, dirErr, "generate", "openapi"); code == 0 {
			t.Fatal("openapi accepted directory at openapi.json")
		}

		// doctorStatic runtime manifest failure & snapshotDoctorModuleFiles failure (go.sum is a directory).
		dirDoc := create(t, false)
		_ = os.Remove(filepath.Join(dirDoc, "runtime-manifest.json"))
		if _, err := (CLI{Dir: dirDoc, Out: io.Discard}).doctorStatic(context.Background()); err == nil {
			t.Fatal("doctorStatic accepted missing manifest")
		}
		dirDoc2 := create(t, false)
		_ = os.Remove(filepath.Join(dirDoc2, "go.sum"))
		if err := os.MkdirAll(filepath.Join(dirDoc2, "go.sum"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := (CLI{Dir: dirDoc2, Out: io.Discard, Command: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }}).doctorStatic(context.Background()); err == nil {
			t.Fatal("doctorStatic accepted directory go.sum pre-build")
		}
		_ = os.RemoveAll(filepath.Join(dirDoc2, "go.sum"))
		postSnapFail := CLI{Dir: dirDoc2, Out: io.Discard, Command: func(context.Context, string, ...string) ([]byte, error) {
			_ = os.Remove(filepath.Join(dirDoc2, "go.sum"))
			_ = os.MkdirAll(filepath.Join(dirDoc2, "go.sum"), 0755)
			return nil, nil
		}}
		if _, err := postSnapFail.doctorStatic(context.Background()); err == nil {
			t.Fatal("doctorStatic accepted directory go.sum post-build")
		}

		// commitStagedModule: rename moduleStage failure & first replaceStagedRegularFile failure.
		dirCommit := create(t, false)
		regPath := filepath.Join(dirCommit, "modules", "registry.go")
		projPath := filepath.Join(dirCommit, "pangolin.json")
		prevReg, _ := os.ReadFile(regPath)
		prevProj, _ := os.ReadFile(projPath)
		st := t.TempDir()
		_ = os.WriteFile(filepath.Join(st, "registry.go"), prevReg, 0644)
		_ = os.WriteFile(filepath.Join(st, "pangolin.json"), prevProj, 0644)
		if err := (CLI{Dir: dirCommit}).commitStagedModule(filepath.Join(dirCommit, "modules", "m2"), st, regPath, projPath, prevReg, prevProj); err == nil {
			t.Fatal("commitStagedModule accepted missing stage/module")
		}
		_ = os.MkdirAll(filepath.Join(st, "module"), 0755)
		origStaged := stagedRename
		stagedRename = func(string, string) error { return errors.New("reg fail") }
		err = (CLI{Dir: dirCommit}).commitStagedModule(filepath.Join(dirCommit, "modules", "m2"), st, regPath, projPath, prevReg, prevProj)
		stagedRename = origStaged
		if err == nil {
			t.Fatal("commitStagedModule swallowed registry replace fail")
		}

		// writePresetModule skeleton ignoring bookstore dep.
		st2 := t.TempDir()
		if err := (CLI{Dir: dirCommit}).writePresetModule(st2, "custommod", "", Project{Name: "bookstore", Profile: "tenant-only"}, []string{"bookstore", "persistence"}); err != nil {
			t.Fatalf("writePresetModule skeleton failed: %v", err)
		}

		// upgrade helpers: classifyThreeWay conflict on remove, invalid flags, invalid project/manifest JSON, missing copy sources,
		// restoreUpgradeBackupState with missing backup, upgradeRuntime cancel between step 3 and step 4, upgradeVerify error paths.
		if got := classifyThreeWay(true, "old", true, "user", false, ""); got != "conflict" {
			t.Fatalf("expected conflict, got %q", got)
		}
		if code, _ := invoke(t, dirCommit, "upgrade", "--dry-run", "--badflag"); code == 0 {
			t.Fatal("upgrade --dry-run accepted unknown flag")
		}
		if err := copyUpgradeDirectory(filepath.Join(tmp, "nope"), filepath.Join(tmp, "dst")); err == nil {
			t.Fatal("copyUpgradeDirectory accepted missing source")
		}
		if err := copyUpgradeFile(filepath.Join(tmp, "nope"), filepath.Join(tmp, "dst2")); err == nil {
			t.Fatal("copyUpgradeFile accepted missing source")
		}
		if err := restoreUpgradeBackup(CLI{Dir: tmp}, filepath.Join(tmp, "no-stage"), filepath.Join(tmp, "no-backup")); err == nil {
			t.Fatal("restoreUpgradeBackup succeeded with missing backup")
		}

		dirBadJSON := t.TempDir()
		_ = os.WriteFile(filepath.Join(dirBadJSON, "pangolin.json"), []byte(`{bad`), 0644)
		if _, err := (CLI{Dir: dirBadJSON}).readUpgradeProject(); err == nil {
			t.Fatal("readUpgradeProject accepted bad JSON")
		}
		_ = os.WriteFile(filepath.Join(dirBadJSON, "pangolin.json"), []byte(`{"name":"demo","version":"`+Version+`","profile":"tenant-only","modules":{"a":["b"],"b":["a"]}}`), 0644)
		if _, err := (CLI{Dir: dirBadJSON}).readUpgradeProject(); err == nil {
			t.Fatal("readUpgradeProject accepted cycle")
		}
		_ = os.WriteFile(filepath.Join(dirBadJSON, "runtime-manifest.json"), []byte(`{bad`), 0644)
		if _, err := (CLI{Dir: dirBadJSON}).readUpgradeManifest(); err == nil {
			t.Fatal("readUpgradeManifest accepted bad JSON")
		}
		if err := (CLI{Dir: dirBadJSON}).upgradeVerify(context.Background()); err == nil {
			t.Fatal("upgradeVerify accepted invalid project")
		}

		// Context canceled between step 3 and step 4 in upgradeRuntime triggers rollback.
		dirCancel := create(t, false)
		origUpRename := upgradeRename
		ctxCancel, cancelFn := context.WithCancel(context.Background())
		stepNum := 0
		upgradeRename = func(oldpath, newpath string) error {
			stepNum++
			err := origUpRename(oldpath, newpath)
			if stepNum == 3 {
				cancelFn()
			}
			return err
		}
		err = (CLI{Dir: dirCancel, Out: io.Discard, Err: io.Discard}).upgradeRuntime(ctxCancel)
		upgradeRename = origUpRename
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after step 3, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(dirCancel, "pangolin.json")); statErr != nil {
			t.Fatalf("rollback after step-3 cancel did not restore pangolin.json: %v", statErr)
		}
	})
}

type fakeScaffoldConnector struct {
	mu       *sync.Mutex
	rows     *[][]driver.Value
	rowErr   *error
	queryErr *error
	pingErr  *error
}

func (c *fakeScaffoldConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakeScaffoldConn{c: c}, nil
}
func (c *fakeScaffoldConnector) Driver() driver.Driver { return nil }

type fakeScaffoldConn struct{ c *fakeScaffoldConnector }

func (f *fakeScaffoldConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unsupported")
}
func (f *fakeScaffoldConn) Close() error              { return nil }
func (f *fakeScaffoldConn) Begin() (driver.Tx, error) { return nil, errors.New("unsupported") }
func (f *fakeScaffoldConn) Ping(context.Context) error {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	return *f.c.pingErr
}
func (f *fakeScaffoldConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	if *f.c.queryErr != nil {
		return nil, *f.c.queryErr
	}
	cp := make([][]driver.Value, len(*f.c.rows))
	copy(cp, *f.c.rows)
	return &fakeScaffoldRows{rows: cp, rowErr: *f.c.rowErr}, nil
}

type fakeScaffoldRows struct {
	rows   [][]driver.Value
	idx    int
	rowErr error
}

func (r *fakeScaffoldRows) Columns() []string { return []string{"version_id", "is_applied"} }
func (r *fakeScaffoldRows) Close() error      { return nil }
func (r *fakeScaffoldRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		if r.rowErr != nil {
			return r.rowErr
		}
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestScaffoldMultiDBSpecAndSQLiteStatusLedger(t *testing.T) {
	// Driver & version-table resolution across postgres, mysql, sqlite, and env overrides.
	t.Setenv("PANGOLIN_MIGRATION_DRIVER", "")
	t.Setenv("PANGOLIN_DATABASE_DRIVER", "")
	for _, tc := range []struct {
		dsn        string
		wantDriver string
		wantTable  string
	}{
		{"postgres://u:p@127.0.0.1:5432/db", "pgx", "pangolin.goose_db_version"},
		{"postgresql://u:p@127.0.0.1:5432/db", "pgx", "pangolin.goose_db_version"},
		{"u:p@tcp(127.0.0.1:3306)/db?parseTime=true", "mysql", "pangolin_goose_db_version"},
		{"mysql://u:p@127.0.0.1:3306/db?parseTime=true", "mysql", "pangolin_goose_db_version"},
		{"mysql://127.0.0.1:3306", "mysql", "pangolin_goose_db_version"},
		{"mysql://bad\x7furl", "mysql", "pangolin_goose_db_version"},
		{"sqlite:///tmp/a.db", "sqlite", "pangolin_goose_db_version"},
		{"sqlite3://:memory:", "sqlite", "pangolin_goose_db_version"},
		{":memory:", "sqlite", "pangolin_goose_db_version"},
		{"file:memdb?mode=memory", "sqlite", "pangolin_goose_db_version"},
		{"/tmp/local.db", "sqlite", "pangolin_goose_db_version"},
		{`C:\temp\local.sqlite`, "sqlite", "pangolin_goose_db_version"},
		{"unknown-dsn", "pgx", "pangolin.goose_db_version"},
	} {
		drv, _, tbl := scaffoldSQLSpec(tc.dsn)
		if drv != tc.wantDriver || tbl != tc.wantTable {
			t.Fatalf("scaffoldSQLSpec(%q) = (%q, %q), want (%q, %q)", tc.dsn, drv, tbl, tc.wantDriver, tc.wantTable)
		}
	}
	if got := normalizeMySQLDSN("mysql://u:p@127.0.0.1:3306/db?parseTime=true"); got != "u:p@tcp(127.0.0.1:3306)/db?parseTime=true" {
		t.Fatalf("normalizeMySQLDSN = %q", got)
	}
	if isWindowsDrivePath("ab") || isWindowsDrivePath("1:\\foo") {
		t.Fatal("invalid windows drive path accepted")
	}
	// Existing regular file without .db extension still detected as sqlite.
	extless := filepath.Join(t.TempDir(), "sqlitefile")
	if err := os.WriteFile(extless, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if drv, _, tbl := scaffoldSQLSpec(extless); drv != "sqlite" || tbl != "pangolin_goose_db_version" {
		t.Fatalf("existing file spec = (%q, %q)", drv, tbl)
	}
	// Explicit env driver hints.
	for envVal, wantDrv := range map[string]string{"postgres": "pgx", "mysql": "mysql", "sqlite": "sqlite"} {
		t.Setenv("PANGOLIN_MIGRATION_DRIVER", envVal)
		if drv, _, _ := scaffoldSQLSpec("opaque"); drv != wantDrv {
			t.Fatalf("env %s -> %q, want %q", envVal, drv, wantDrv)
		}
	}
	t.Setenv("PANGOLIN_MIGRATION_DRIVER", "")
	t.Setenv("PANGOLIN_DATABASE_DRIVER", "sqlite")
	if drv, _, _ := scaffoldSQLSpec("opaque"); drv != "sqlite" {
		t.Fatalf("PANGOLIN_DATABASE_DRIVER=sqlite -> %q", drv)
	}
	t.Setenv("PANGOLIN_DATABASE_DRIVER", "")

	// Real SQLite DB end-to-end: pingDatabase, readMigrationLedger, and migrate status.
	dbPath := filepath.Join(t.TempDir(), "scaffold_real.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE pangolin_goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL); INSERT INTO pangolin_goose_db_version (version_id, is_applied) VALUES (3000001, 1);`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	if err := (CLI{}).pingDatabase(context.Background(), dbPath); err != nil {
		t.Fatalf("pingDatabase sqlite: %v", err)
	}
	entries, err := (CLI{}).readMigrationLedger(context.Background(), dbPath)
	if err != nil || len(entries) != 1 || entries[0].Version != 3000001 || !entries[0].Applied {
		t.Fatalf("readMigrationLedger sqlite = (%+v, %v)", entries, err)
	}
	dir := create(t, false)
	t.Setenv("PANGOLIN_MIGRATION_DSN", dbPath)
	var statusOut bytes.Buffer
	if err := (CLI{Dir: dir, Out: &statusOut, Err: &statusOut}).status(context.Background(), nil); err != nil || !strings.Contains(statusOut.String(), "3000001 applied=true") {
		t.Fatalf("status sqlite = (%v, %q)", err, statusOut.String())
	}
}
