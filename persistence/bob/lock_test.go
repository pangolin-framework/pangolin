package bob_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/stephenafamo/bob"
	bobsqlite "github.com/stephenafamo/bob/dialect/sqlite"
	"github.com/stephenafamo/bob/dialect/sqlite/dialect"
	"github.com/stephenafamo/bob/dialect/sqlite/sm"
	"github.com/stephenafamo/scan"
)

func TestRowLockGuardModRequiresReadWriteUOW(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "bob_lock.db"), MaxOpen: 2, Key: "bob-lock"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	if _, err := res.Pool().Exec(`CREATE TABLE books (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, scope_kind TEXT NOT NULL, scope_id TEXT NOT NULL, title TEXT NOT NULL);
		INSERT INTO books VALUES ('b1', 't-a', 'tenant', 't-a', 'A');`); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	ctx := testScopedCtx(t, "t-a")
	exec := pangobob.Executor{}
	guard := pangobob.RowLockGuardMod[*dialect.SelectQuery]()
	owner := pangobob.ContextualOwnerMod[*dialect.SelectQuery]("", database.OwnerModeScopeAware)
	type row struct {
		ID string `db:"id"`
	}
	run := func(c context.Context) ([]row, error) {
		q := bobsqlite.Select(sm.Columns("id"), sm.From("books"))
		c, err := owner.Apply(c, q.Expression)
		if err != nil {
			return nil, err
		}
		if c, err = guard.Apply(c, q.Expression); err != nil {
			return nil, err
		}
		return bob.All(c, exec, q, scan.StructMapper[row]())
	}
	if _, err := run(ctx); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("outside UOW = %v, want ErrRequired", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		_, err := run(c)
		return err
	}); !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("read-only UOW = %v, want ErrReadOnly", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		rows, err := run(c)
		if err == nil && (len(rows) != 1 || rows[0].ID != "b1") {
			t.Fatalf("locked rows = %+v", rows)
		}
		return err
	}); err != nil {
		t.Fatalf("read-write UOW: %v", err)
	}
}
