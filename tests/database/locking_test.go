//go:build integration

package databasecontracts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// lockedRead reads one fixture row of the trusted owner with a row lock,
// through the write-guarded QueryRowWrite as the RowLock contract requires.
func (s fixtureStore) lockedRead(ctx context.Context, lock database.RowLock, id string) (int64, error) {
	ex, err := database.Current(ctx)
	if err != nil {
		return 0, err
	}
	o, err := database.CurrentOwner(ctx)
	if err != nil {
		return 0, err
	}
	clause, args := database.OwnerPredicate(s.dialect, "", o)
	lockSQL, err := s.dialect.RowLockClause(lock)
	if err != nil {
		return 0, err
	}
	query := "SELECT " + s.dialect.Identifier("value") + " FROM " + s.tableRef() + " WHERE " + clause + " AND " + s.dialect.Identifier("id") + " = " + s.dialect.Placeholder(len(args)+1) + lockSQL
	var value int64
	err = ex.QueryRowWrite(ctx, query, append(args, id)...).Scan(&value)
	return value, err
}

// firstUnlocked returns the smallest id not locked by another transaction.
func (s fixtureStore) firstUnlocked(ctx context.Context) (string, error) {
	ex, err := database.Current(ctx)
	if err != nil {
		return "", err
	}
	o, err := database.CurrentOwner(ctx)
	if err != nil {
		return "", err
	}
	clause, args := database.OwnerPredicate(s.dialect, "", o)
	lockSQL, err := s.dialect.RowLockClause(database.RowLockUpdateSkipLocked)
	if err != nil {
		return "", err
	}
	query := "SELECT " + s.dialect.Identifier("id") + " FROM " + s.tableRef() + " WHERE " + clause + " ORDER BY " + s.dialect.Identifier("id") + " LIMIT 1" + lockSQL
	var id string
	err = ex.QueryRowWrite(ctx, query, args...).Scan(&id)
	return id, err
}

func (s fixtureStore) setValue(ctx context.Context, id string, value int64) error {
	ex, err := database.Current(ctx)
	if err != nil {
		return err
	}
	o, err := database.CurrentOwner(ctx)
	if err != nil {
		return err
	}
	query := "UPDATE " + s.tableRef() +
		" SET " + s.dialect.Identifier("value") + " = " + s.dialect.Placeholder(1) +
		" WHERE " + s.dialect.Identifier("tenant_id") + " = " + s.dialect.Placeholder(2) +
		" AND " + s.dialect.Identifier("scope_kind") + " = " + s.dialect.Placeholder(3) +
		" AND " + s.dialect.Identifier("scope_id") + " = " + s.dialect.Placeholder(4) +
		" AND " + s.dialect.Identifier("id") + " = " + s.dialect.Placeholder(5)
	res, err := ex.Exec(ctx, query, value, o.TenantID, o.ScopeKind, o.ScopeID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected != 1 {
		return database.ErrNoRows
	}
	return nil
}

// holdLock locks id with FOR UPDATE inside a ReadWrite UOW, signals locked,
// waits for release, then writes value and commits.
func holdLock(t *testing.T, m uow.UnitOfWorkManager, ctx context.Context, store fixtureStore, id string, value int64, locked chan<- struct{}, release <-chan struct{}) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			if _, err := store.lockedRead(c, database.RowLockUpdate, id); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			return store.setValue(c, id, value)
		})
	}()
	return done
}

func runRowLockContract(t *testing.T, m uow.UnitOfWorkManager, ctx context.Context, store fixtureStore) {
	t.Helper()
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := database.Current(c)
		if err != nil {
			return err
		}
		if err := store.insert(c, ex, "lock-1", 1); err != nil {
			return err
		}
		return store.insert(c, ex, "lock-2", 1)
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("for-update-serializes-and-reads-committed-value", func(t *testing.T) {
		locked, release := make(chan struct{}), make(chan struct{})
		done := holdLock(t, m, ctx, store, "lock-1", 2, locked, release)
		<-locked
		var got int64
		entered := make(chan struct{})
		waitDone := make(chan error, 1)
		go func() {
			waitDone <- m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
				close(entered)
				var err error
				got, err = store.lockedRead(c, database.RowLockUpdate, "lock-1")
				return err
			})
		}()
		<-entered
		//archguard:allow-test-wait reason=verify concurrent SQL FOR UPDATE blocks while first transaction holds uncommitted row X-lock
		select {
		case err := <-waitDone:
			close(release)
			<-done
			t.Fatalf("FOR UPDATE did not block on held row lock (got=%d err=%v)", got, err)
		case <-time.After(60 * time.Millisecond):
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if waitErr := <-waitDone; waitErr != nil || got != 2 {
			t.Fatalf("waiting FOR UPDATE read = %d, %v; want committed 2", got, waitErr)
		}
	})

	t.Run("nowait-fails-and-skip-locked-skips", func(t *testing.T) {
		locked, release := make(chan struct{}), make(chan struct{})
		done := holdLock(t, m, ctx, store, "lock-1", 3, locked, release)
		<-locked
		nowaitErr := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			_, err := store.lockedRead(c, database.RowLockUpdateNoWait, "lock-1")
			return err
		})
		var skipped string
		skipErr := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			var err error
			skipped, err = store.firstUnlocked(c)
			return err
		})
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if nowaitErr == nil {
			t.Fatal("FOR UPDATE NOWAIT acquired a held row lock")
		}
		if skipErr != nil || skipped != "lock-2" {
			t.Fatalf("SKIP LOCKED = %q, %v; want lock-2", skipped, skipErr)
		}
	})

	t.Run("locked-read-rejected-in-read-only-uow", func(t *testing.T) {
		err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
			_, err := store.lockedRead(c, database.RowLockShare, "lock-1")
			return err
		})
		if !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("locked read in ReadOnly UOW = %v", err)
		}
	})
}

func TestDatabasePostgresRowLockContract(t *testing.T) {
	admin := poolFromEnv(t, "PANGOLIN_M1_ADMIN_DSN")
	app := poolFromEnv(t, "PANGOLIN_DATABASE_POSTGRES_DSN")
	setupPostgresFixture(t, admin, app)
	m := newManager(t, &postgres.Resource{Pool: app})
	store := fixtureStore{dialect: database.PostgresDialect, table: postgresFixtureSchema + "." + scopedFixtureTable}
	runRowLockContract(t, m, binding(t, "tenant-a"), store)
}

func TestDatabaseMySQLRowLockContract(t *testing.T) {
	resource, closeFn := mysqlFromEnv(t)
	defer closeFn()
	setupMySQLFixture(t, resource)
	m := newManager(t, resource)
	ctx := binding(t, "tenant-a")
	store := fixtureStore{dialect: database.MySQLDialect, table: scopedFixtureTable}
	runRowLockContract(t, m, ctx, store)

	// The EntityMeta helper routes a locked select through the write guard.
	type record struct{}
	meta := database.MustEntityMeta[record](database.EntityConfig{Table: scopedFixtureTable})
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		var v int64
		return meta.Select("value").Where(func(w *database.WhereBuilder) { w.Eq("id", "lock-2") }).ForUpdate().QueryRow(c, database.MySQLDialect).Scan(&v)
	}); err != nil {
		t.Fatalf("EntityMeta ForUpdate on MySQL: %v", err)
	}
}

func TestDatabasePostgresAdvisoryXactLockContract(t *testing.T) {
	app := poolFromEnv(t, "PANGOLIN_DATABASE_POSTGRES_DSN")
	m := newManager(t, &postgres.Resource{Pool: app})
	ctx := binding(t, "tenant-a")
	try := func() (bool, error) {
		var ok bool
		err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			var err error
			ok, err = postgres.TryAdvisoryXactLock(c, "pangolin-test", "advisory-1")
			return err
		})
		return ok, err
	}
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			locked, release := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
					if err := postgres.AdvisoryXactLock(c, "pangolin-test", "advisory-1"); err != nil {
						close(locked)
						return err
					}
					close(locked)
					<-release
					if outcome == "rollback" {
						return errors.New("rollback on purpose")
					}
					return nil
				})
			}()
			<-locked
			if ok, err := try(); err != nil || ok {
				t.Fatalf("held advisory lock acquired by another transaction: %v, %v", ok, err)
			}
			close(release)
			err := <-done
			if outcome == "commit" && err != nil {
				t.Fatal(err)
			}
			if ok, err := try(); err != nil || !ok {
				t.Fatalf("advisory lock not released after %s: %v, %v", outcome, ok, err)
			}
		})
	}
}
