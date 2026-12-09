package scaffold

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLISeedDryRunAndExecution(t *testing.T) {
	dir := t.TempDir()
	proj := `{"name":"demo","version":"` + Version + `","profile":"tenant-only","modules":{"bookstore":["persistence"],"persistence":[]}}`
	if err := os.WriteFile(filepath.Join(dir, "pangolin.json"), []byte(proj), 0o644); err != nil {
		t.Fatalf("write pangolin.json: %v", err)
	}

	// 1. --dry-run prints Module DAG order and tenant targets without needing cmd/seed.
	var out, errBuf bytes.Buffer
	code := (CLI{Dir: dir, Out: &out, Err: &errBuf}).Run(context.Background(), []string{"seed", "--tenant", "t1,t2", "--dry-run"})
	if code != 0 {
		t.Fatalf("seed --dry-run failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "module order: persistence -> bookstore") {
		t.Fatalf("expected DAG order in output, got: %s", out.String())
	}
	if !strings.Contains(out.String(), "targets: t1, t2") {
		t.Fatalf("expected targets in output, got: %s", out.String())
	}

	// 2. Non-dry-run with cmd/seed delegates to `go run ./cmd/seed`.
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "seed"), 0o755); err != nil {
		t.Fatalf("mkdir cmd/seed: %v", err)
	}
	var gotCmd string
	var gotArgs []string
	out.Reset()
	errBuf.Reset()
	code = (CLI{
		Dir: dir,
		Out: &out,
		Err: &errBuf,
		Command: func(_ context.Context, name string, args ...string) ([]byte, error) {
			gotCmd = name
			gotArgs = args
			return []byte("seeded ok\n"), nil
		},
	}).Run(context.Background(), []string{"seed", "--tenant", "t1", "--module", "bookstore"})
	if code != 0 {
		t.Fatalf("seed run failed (%d): %s", code, errBuf.String())
	}
	if gotCmd != "go" || strings.Join(gotArgs, " ") != "run ./cmd/seed --tenant t1 --module bookstore" {
		t.Fatalf("unexpected command invocation: %s %v", gotCmd, gotArgs)
	}
}

func TestCLINewGeneratesAgentsMD(t *testing.T) {
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	code := (CLI{Dir: dir, Out: &out, Err: &errBuf}).Run(context.Background(), []string{"new", "myshop", "--template", "modular-monolith"})
	if code != 0 {
		t.Fatalf("new failed (%d): %s", code, errBuf.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "myshop", "AGENTS.md"))
	if err != nil {
		t.Fatalf("expected generated AGENTS.md: %v", err)
	}
	text := string(raw)
	for _, want := range []string{"myshop", "ModuleMetadata", "pangolin module add", "persistence/uow", "database.CurrentOwner", "tools/archguard", "pangolin seed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("generated AGENTS.md missing %q", want)
		}
	}
	copilotRaw, err := os.ReadFile(filepath.Join(dir, "myshop", ".github", "copilot-instructions.md"))
	if err != nil {
		t.Fatalf("expected generated .github/copilot-instructions.md: %v", err)
	}
	if !strings.Contains(string(copilotRaw), "ModuleMetadata") || !strings.Contains(string(copilotRaw), "archguard_test.go") {
		t.Fatalf("generated copilot-instructions.md missing module contract guardrail")
	}
	guardRaw, err := os.ReadFile(filepath.Join(dir, "myshop", "archguard_test.go"))
	if err != nil {
		t.Fatalf("expected generated archguard_test.go: %v", err)
	}
	guardText := string(guardRaw)
	for _, want := range []string{"EnforceModuleContracts:", "EnforceClockDiscipline:", "EnforceTestClockDiscipline:"} {
		if !strings.Contains(guardText, want) {
			t.Fatalf("generated archguard_test.go missing %s", want)
		}
	}
}
