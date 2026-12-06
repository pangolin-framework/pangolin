package bob_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	pangolinbob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/bob/dialect/psql"
	"github.com/stephenafamo/bob/dialect/psql/sm"
	"github.com/stephenafamo/scan"
	_ "modernc.org/sqlite"
)

func boundBobCtx(t *testing.T) context.Context {
	t.Helper()
	res := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-bob"}, "t-bob", true
	})
	ctx, err := res.Bind(context.Background(), scope.ScopeRef{TenantID: "t-bob", Kind: "tenant", ID: "t-bob"})
	if err != nil {
		t.Fatalf("scope.Bind: %v", err)
	}
	return ctx
}

func openBobSQLite(t *testing.T) (*sql.DB, uow.UnitOfWorkManager) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1, Key: "bob-uc"})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	if _, err := res.Pool().Exec(`CREATE TABLE uc_bob_items (id TEXT PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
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
	return res.Pool(), mgr
}

func TestUC_BOB_01_ExecutesInsideUOWExecutorAndDiscardsOnRollback(t *testing.T) {
	db, mgr := openBobSQLite(t)
	ex := pangolinbob.Executor{}

	t.Run("happy-bob-query-commits-inside-rw-uow", func(t *testing.T) {
		if err := mgr.Within(boundBobCtx(t), uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := ex.ExecContext(work, `INSERT INTO uc_bob_items(id, val) VALUES ('b1', 'ok')`)
			return err
		}); err != nil {
			t.Fatalf("bob ExecContext commit: %v", err)
		}
		var cnt int
		_ = db.QueryRow(`SELECT COUNT(*) FROM uc_bob_items WHERE id='b1'`).Scan(&cnt)
		if cnt != 1 {
			t.Fatalf("expected 1 committed row, got %d", cnt)
		}
	})

	t.Run("negative-rollback-discards-bob-insert", func(t *testing.T) {
		err := mgr.Within(boundBobCtx(t), uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := ex.ExecContext(work, `INSERT INTO uc_bob_items(id, val) VALUES ('b-rb', 'no')`); err != nil {
				return err
			}
			return errors.New("abort-tx")
		})
		if err == nil {
			t.Fatal("expected rollback")
		}
		var cnt int
		_ = db.QueryRow(`SELECT COUNT(*) FROM uc_bob_items WHERE id='b-rb'`).Scan(&cnt)
		if cnt != 0 {
			t.Fatalf("rolled-back bob insert left %d rows", cnt)
		}
	})

	t.Run("boundary-write-in-readonly-uow-rejected-and-select-succeeds", func(t *testing.T) {
		var val string
		err := mgr.Within(boundBobCtx(t), uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			rows, err := ex.QueryContext(work, `SELECT val FROM uc_bob_items WHERE id='b1'`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			if rows.Next() {
				_ = rows.Scan(&val)
			}
			return rows.Err()
		})
		if err != nil || val != "ok" {
			t.Fatalf("bob ReadOnly QueryContext = (%q, %v)", val, err)
		}
		err = mgr.Within(boundBobCtx(t), uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			_, werr := pangolinbob.WriteGuardHook(work, ex, struct{}{})
			return werr
		})
		if !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("WriteGuardHook in ReadOnly err = %v, want ErrReadOnly", err)
		}
		q := psql.Select(sm.Columns("id"), sm.From("uc_bob_items"))
		if _, err := bob.All(context.Background(), ex, q, scan.SingleColumnMapper[string]); err == nil {
			t.Fatal("expected bob query outside UOW to fail")
		}
	})
}

func TestUC_BOB_02_UsedOutsideUOWRejected(t *testing.T) {
	_, _ = openBobSQLite(t)
	ex := pangolinbob.Executor{}

	t.Run("negative-exec-outside-uow-rejected", func(t *testing.T) {
		if _, err := ex.ExecContext(context.Background(), `INSERT INTO uc_bob_items(id, val) VALUES ('x', 'y')`); !errors.Is(err, uow.ErrRequired) {
			t.Fatalf("ExecContext outside UOW err = %v, want ErrRequired", err)
		}
	})

	t.Run("negative-query-outside-uow-rejected", func(t *testing.T) {
		if _, err := ex.QueryContext(context.Background(), `SELECT 1`); !errors.Is(err, uow.ErrRequired) {
			t.Fatalf("QueryContext outside UOW err = %v, want ErrRequired", err)
		}
	})

	t.Run("boundary-write-guard-hook-rejects-outside-uow-or-readonly", func(t *testing.T) {
		if _, err := pangolinbob.WriteGuardHook(context.Background(), ex, struct{}{}); err == nil {
			t.Fatal("expected WriteGuardHook outside UOW to fail")
		}
		_ = database.SQLiteDialect
	})
}
