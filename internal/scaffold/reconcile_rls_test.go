package scaffold

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
)

func TestReconcileRLSCLI(t *testing.T) {
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	cli := CLI{Dir: dir, Out: &out, Err: &errBuf}
	if code := cli.Run(context.Background(), []string{"new", "rlsapp", "--template", "modular-monolith", "--with", "organization"}); code != 0 {
		t.Fatalf("new project failed: %s", errBuf.String())
	}
	projDir := filepath.Join(dir, "rlsapp")
	if err := os.MkdirAll(filepath.Join(projDir, "modules", "orders", "migrations"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "modules", "orders", "migrations", "5000001_orders.sql"), []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Register orders in pangolin.json.
	pjPath := filepath.Join(projDir, "pangolin.json")
	raw, _ := os.ReadFile(pjPath)
	var proj Project
	if err := json.Unmarshal(raw, &proj); err != nil {
		t.Fatalf("unmarshal pangolin.json: %v", err)
	}
	if proj.Modules == nil {
		proj.Modules = map[string][]string{}
	}
	proj.Modules["orders"] = []string{}
	updated, err := json.MarshalIndent(proj, "", "  ")
	if err != nil {
		t.Fatalf("marshal pangolin.json: %v", err)
	}
	if err := os.WriteFile(pjPath, append(updated, '\n'), 0644); err != nil {
		t.Fatal(err)
	}

	// Reject invalid mode.
	out.Reset()
	errBuf.Reset()
	pcli := CLI{Dir: projDir, Out: &out, Err: &errBuf}
	if code := pcli.Run(context.Background(), []string{"migrate", "reconcile-rls", "--mode=invalid", "--dsn=postgres://u:p@localhost/db"}); code == 0 {
		t.Fatal("expected failure for invalid --mode")
	}

	// Reject non-Postgres DSN.
	out.Reset()
	errBuf.Reset()
	if code := pcli.Run(context.Background(), []string{"migrate", "reconcile-rls", "--mode=app_only", "--dsn=sqlite://local.db"}); code == 0 || !strings.Contains(errBuf.String(), "only supports PostgreSQL") {
		t.Fatalf("expected non-PG rejection, code=%d err=%s", code, errBuf.String())
	}

	// Reject missing DSN.
	t.Setenv("PANGOLIN_MIGRATION_DSN", "")
	out.Reset()
	errBuf.Reset()
	if code := pcli.Run(context.Background(), []string{"migrate", "reconcile-rls", "--mode=app_only"}); code == 0 {
		t.Fatal("expected failure when DSN is missing")
	}

	// Stub reconcile func to verify framework + organization + bookstore + user migrations are gathered.
	origOpen := openScaffoldSQL
	origRec := reconcilePostgresRLSFunc
	t.Cleanup(func() {
		openScaffoldSQL = origOpen
		reconcilePostgresRLSFunc = origRec
	})
	openScaffoldSQL = func(string) (*sql.DB, error) {
		return sql.Open("sqlite", ":memory:")
	}
	var gotMode dbport.RLSMode
	var gotMods []migration.ModuleMigrations
	reconcilePostgresRLSFunc = func(_ context.Context, _ *sql.DB, _ fs.FS, modules []migration.ModuleMigrations, mode dbport.RLSMode) (migration.ReconcileResult, error) {
		gotMode = mode
		gotMods = modules
		return migration.ReconcileResult{Mode: mode, ReconciledVersions: len(modules), TablesProcessed: 12}, nil
	}

	out.Reset()
	errBuf.Reset()
	if code := pcli.Run(context.Background(), []string{"migrate", "reconcile-rls", "--mode=enforced", "--dsn=postgres://u:p@127.0.0.1:5432/test"}); code != 0 {
		t.Fatalf("expected success, got code=%d err=%s", code, errBuf.String())
	}
	if gotMode != dbport.RLSEnforced {
		t.Fatalf("got mode %q, want enforced", gotMode)
	}
	seen := map[string]bool{}
	for _, m := range gotMods {
		seen[m.Module] = true
	}
	for _, want := range []string{"tenant", "audit", "scope", "events", "capacity", "idempotency", "organization", "bookstore", "user-orders"} {
		if !seen[want] {
			t.Fatalf("missing module %q in collected migrations: %+v", want, gotMods)
		}
	}
	if !strings.Contains(out.String(), "reconciled PostgreSQL RLS mode=enforced") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
}
