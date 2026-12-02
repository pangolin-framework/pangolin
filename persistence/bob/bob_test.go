package bob_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/stephenafamo/bob"
	bobsqlite "github.com/stephenafamo/bob/dialect/sqlite"
	"github.com/stephenafamo/bob/dialect/sqlite/dialect"
	"github.com/stephenafamo/bob/dialect/sqlite/sm"
	"github.com/stephenafamo/scan"
)

func testScopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "user-1", Kind: "user"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{
		TenantID: tenantID,
		Kind:     "tenant",
		ID:       tenantID,
	})
	if err != nil {
		t.Fatalf("scope.Bind: %v", err)
	}
	return ctx
}

func TestBobExecutorWithUOWOwnerAndSoftDeleteMods(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "bob_adapter.db"),
		MaxOpen: 2,
		Key:     "bob-sqlite",
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	_, err = res.Pool().Exec(`
		CREATE TABLE books (
			id TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			title TEXT NOT NULL,
			deleted_at TEXT
		);
		INSERT INTO books VALUES ('b1', 't-a', 'tenant', 't-a', 'Active A', NULL);
		INSERT INTO books VALUES ('b2', 't-a', 'tenant', 't-a', 'Deleted A', '2026-01-01T00:00:00Z');
		INSERT INTO books VALUES ('b3', 't-b', 'tenant', 't-b', 'Active B', NULL);
	`)
	if err != nil {
		t.Fatalf("seed schema: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}

	ctxA := testScopedCtx(t, "t-a")
	exec := pangobob.Executor{}
	type bookRow struct {
		ID    string `db:"id"`
		Title string `db:"title"`
	}

	ownerMod := pangobob.ContextualOwnerMod[*dialect.SelectQuery]("", database.OwnerModeScopeAware)
	softDelMod := pangobob.ContextualSoftDeleteMod[*dialect.SelectQuery]("", "deleted_at")

	// 1. Default ReadOnly UOW sees only tenant t-a's non-deleted rows.
	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q := bobsqlite.Select(
			sm.Columns("id", "title"),
			sm.From("books"),
		)
		txCtx, err := ownerMod.Apply(txCtx, q.Expression)
		if err != nil {
			return err
		}
		txCtx, err = softDelMod.Apply(txCtx, q.Expression)
		if err != nil {
			return err
		}
		rows, err := bob.All(txCtx, exec, q, scan.StructMapper[bookRow]())
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "b1" {
			t.Fatalf("expected only active row b1 for t-a, got %+v", rows)
		}

		// 2. Disabling SoftDelete reveals b2 for t-a, but NEVER leaks t-b's b3.
		allCtx, err := datafilter.WithDisabled[domain.SoftDeleteEntity](txCtx)
		if err != nil {
			return err
		}
		q2 := bobsqlite.Select(sm.Columns("id", "title"), sm.From("books"))
		allCtx, err = ownerMod.Apply(allCtx, q2.Expression)
		if err != nil {
			return err
		}
		allCtx, err = softDelMod.Apply(allCtx, q2.Expression)
		if err != nil {
			return err
		}
		rowsAll, err := bob.All(allCtx, exec, q2, scan.StructMapper[bookRow]())
		if err != nil {
			return err
		}
		if len(rowsAll) != 2 {
			t.Fatalf("expected 2 rows (b1, b2) for t-a with SoftDelete disabled, got %+v", rowsAll)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("ReadOnly Within: %v", err)
	}

	// 3. WriteGuardHook and ExecContext fail closed in ReadOnly UOW (even on SQLite).
	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("expected uow.ErrReadOnly from WriteGuardHook, got %v", err)
		}
		if _, err := exec.ExecContext(txCtx, "DELETE FROM books WHERE id = ?", "b1"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("expected uow.ErrReadOnly from ExecContext, got %v", err)
		}
		return uow.ErrReadOnly
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("expected ReadOnly UOW to fail with ErrReadOnly, got %v", err)
	}

	// 4. ReadWrite UOW allows WriteGuardHook and commits via bob.Executor.
	err = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		wCtx, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{})
		if err != nil {
			return err
		}
		res, err := exec.ExecContext(wCtx, "INSERT INTO books VALUES (?, ?, ?, ?, ?, NULL)", "b4", "t-a", "tenant", "t-a", "Created via Bob")
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			t.Fatalf("expected 1 row affected, got %d", n)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadWrite Within: %v", err)
	}
}
