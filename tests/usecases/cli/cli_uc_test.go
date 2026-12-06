package cli_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	buildOnce sync.Once
	cliBin    string
	repoRoot  string
	buildErr  error
)

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	dir := wd
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && strings.Contains(string(b), "module github.com/pangolin-framework/pangolin\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate pangolin repo root from %s", wd)
		}
		dir = parent
	}
}

func pangolinCLI(t *testing.T) (string, string) {
	t.Helper()
	root := findRepoRoot(t)
	buildOnce.Do(func() {
		repoRoot = root
		tmpDir, err := os.MkdirTemp("", "pangolin-uc-cli-*")
		if err != nil {
			buildErr = err
			return
		}
		binName := "pangolin"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		cliBin = filepath.Join(tmpDir, binName)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/pangolin")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &exec.ExitError{Stderr: out}
		}
	})
	if buildErr != nil {
		t.Fatalf("build pangolin CLI: %v (%s)", buildErr, string(func() []byte {
			if ee, ok := buildErr.(*exec.ExitError); ok {
				return ee.Stderr
			}
			return nil
		}()))
	}
	return cliBin, repoRoot
}

func runCLI(t *testing.T, bin, dir string, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if err == nil {
		return 0, buf.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), buf.String()
	}
	t.Fatalf("runCLI(%v): %v", args, err)
	return -1, ""
}

func runGoInScaffold(t *testing.T, root, appDir string, args ...string) (int, string) {
	t.Helper()
	// Ensure scaffolded module resolves the local pangolin worktree in offline sandboxes if no replace is present.
	goModPath := filepath.Join(appDir, "go.mod")
	if b, err := os.ReadFile(goModPath); err == nil && !strings.Contains(string(b), "replace github.com/pangolin-framework/pangolin") {
		_ = os.WriteFile(goModPath, append(b, []byte("\nreplace github.com/pangolin-framework/pangolin => "+filepath.ToSlash(root)+"\n")...), 0o644)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = appDir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if err == nil {
		return 0, buf.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), buf.String()
	}
	return -1, buf.String()
}

func TestUC_CLI_01_NewTenantOnlyBuildsAndTestsCleanly(t *testing.T) {
	bin, root := pangolinCLI(t)

	t.Run("happy-tenant-only-scaffold-go-build-and-go-test-pass", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work, "new", "tenantapp", "--template", "modular-monolith")
		if code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "tenantapp")
		if bCode, bOut := runGoInScaffold(t, root, appDir, "build", "./..."); bCode != 0 {
			t.Fatalf("go build ./... failed (%d): %s", bCode, bOut)
		}
		if tCode, tOut := runGoInScaffold(t, root, appDir, "test", "./..."); tCode != 0 {
			t.Fatalf("go test ./... failed (%d): %s", tCode, tOut)
		}
	})

	t.Run("negative-invalid-template-rejected", func(t *testing.T) {
		work := t.TempDir()
		code, _ := runCLI(t, bin, work, "new", "badapp", "--template", "nonexistent")
		if code == 0 {
			t.Fatal("expected invalid template to exit non-zero")
		}
	})

	t.Run("boundary-tenant-only-does-not-import-organization", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work, "new", "cleanapp", "--template", "modular-monolith")
		if code != 0 {
			t.Fatalf("pangolin new failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "cleanapp")
		lCode, lOut := runGoInScaffold(t, root, appDir, "list", "-deps", "./...")
		if lCode != 0 {
			t.Fatalf("go list -deps failed (%d): %s", lCode, lOut)
		}
		if strings.Contains(lOut, "github.com/pangolin-framework/pangolin/modules/organization") {
			t.Fatalf("tenant-only scaffold unexpectedly imports organization: %s", lOut)
		}
	})
}

func TestUC_CLI_02_OrganizationProfileIncludesFullModuleAndMigrations(t *testing.T) {
	bin, root := pangolinCLI(t)

	t.Run("happy-organization-profile-scaffolds-complete-module-and-migrations", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work, "new", "orgapp", "--template", "modular-monolith", "--with", "organization")
		if code != 0 {
			t.Fatalf("pangolin new --with organization failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "orgapp")
		lCode, lOut := runGoInScaffold(t, root, appDir, "list", "-deps", "./...")
		if lCode != 0 || !strings.Contains(lOut, "github.com/pangolin-framework/pangolin/modules/organization") {
			t.Fatalf("organization profile missing modules/organization dep (%d): %s", lCode, lOut)
		}
		if bCode, bOut := runGoInScaffold(t, root, appDir, "build", "./..."); bCode != 0 {
			t.Fatalf("orgapp go build ./... failed (%d): %s", bCode, bOut)
		}
		if tCode, tOut := runGoInScaffold(t, root, appDir, "test", "./..."); tCode != 0 {
			t.Fatalf("orgapp go test ./... failed (%d): %s", tCode, tOut)
		}
	})

	t.Run("negative-unknown-with-feature-rejected", func(t *testing.T) {
		work := t.TempDir()
		code, _ := runCLI(t, bin, work, "new", "badorg", "--template", "modular-monolith", "--with", "no-such-feature")
		if code == 0 {
			t.Fatal("expected unknown --with feature to exit non-zero")
		}
	})

	t.Run("boundary-realtime-option-also-builds-cleanly", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work, "new", "rtapp", "--template", "modular-monolith", "--with", "organization", "--realtime")
		if code != 0 {
			t.Fatalf("pangolin new --realtime failed (%d): %s", code, out)
		}
		appDir := filepath.Join(work, "rtapp")
		if bCode, bOut := runGoInScaffold(t, root, appDir, "build", "./..."); bCode != 0 {
			t.Fatalf("rtapp go build ./... failed (%d): %s", bCode, bOut)
		}
	})
}

func TestUC_CLI_03_ExistingTargetDirectoryFailsWithoutOverwriting(t *testing.T) {
	bin, _ := pangolinCLI(t)

	t.Run("negative-existing-dir-returns-nonzero-and-preserves-file", func(t *testing.T) {
		work := t.TempDir()
		existing := filepath.Join(work, "existingapp")
		if err := os.MkdirAll(existing, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		sentinel := filepath.Join(existing, "keep.txt")
		if err := os.WriteFile(sentinel, []byte("do-not-clobber"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, out := runCLI(t, bin, work, "new", "existingapp", "--template", "modular-monolith")
		if code == 0 {
			t.Fatalf("expected non-zero exit when target dir exists, got 0: %s", out)
		}
		got, err := os.ReadFile(sentinel)
		if err != nil || string(got) != "do-not-clobber" {
			t.Fatalf("existing file clobbered: (%q, %v)", string(got), err)
		}
	})

	t.Run("negative-existing-file-with-target-name-also-rejected", func(t *testing.T) {
		work := t.TempDir()
		existingFile := filepath.Join(work, "filecollision")
		_ = os.WriteFile(existingFile, []byte("stay"), 0o644)
		code, _ := runCLI(t, bin, work, "new", "filecollision", "--template", "modular-monolith")
		if code == 0 {
			t.Fatal("expected collision with existing file to exit non-zero")
		}
		got, _ := os.ReadFile(existingFile)
		if string(got) != "stay" {
			t.Fatalf("existing file altered: %q", string(got))
		}
	})

	t.Run("happy-fresh-sibling-directory-succeeds", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work, "new", "freshapp", "--template", "modular-monolith")
		if code != 0 {
			t.Fatalf("freshapp failed (%d): %s", code, out)
		}
	})
}

func TestUC_CLI_07_HelpAndUnknownFlagsExitNonZero(t *testing.T) {
	bin, _ := pangolinCLI(t)

	t.Run("happy-root-and-subcommand-help-exit-zero", func(t *testing.T) {
		work := t.TempDir()
		for _, args := range [][]string{{"--help"}, {"new", "--help"}, {"doctor", "--help"}} {
			code, out := runCLI(t, bin, work, args...)
			if code != 0 || strings.TrimSpace(out) == "" {
				t.Fatalf("help %v = (%d, %q), want 0 + usage", args, code, out)
			}
		}
	})

	t.Run("negative-unknown-flag-and-unknown-command-exit-nonzero", func(t *testing.T) {
		work := t.TempDir()
		if code, _ := runCLI(t, bin, work, "new", "x", "--no-such-flag"); code == 0 {
			t.Fatal("expected unknown flag to exit non-zero")
		}
		if code, _ := runCLI(t, bin, work, "unknown-subcommand"); code == 0 {
			t.Fatal("expected unknown subcommand to exit non-zero")
		}
	})

	t.Run("boundary-no-args-prints-usage-and-exits-zero", func(t *testing.T) {
		work := t.TempDir()
		code, out := runCLI(t, bin, work)
		if code != 0 || !strings.Contains(out, "pangolin") {
			t.Fatalf("empty args = (%d, %q), want 0 + usage", code, out)
		}
	})
}
