package database

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func TestRowLockClauseMatrix(t *testing.T) {
	want := map[RowLock]string{
		RowLockNone:             "",
		RowLockUpdate:           " FOR UPDATE",
		RowLockShare:            " FOR SHARE",
		RowLockUpdateNoWait:     " FOR UPDATE NOWAIT",
		RowLockShareNoWait:      " FOR SHARE NOWAIT",
		RowLockUpdateSkipLocked: " FOR UPDATE SKIP LOCKED",
		RowLockShareSkipLocked:  " FOR SHARE SKIP LOCKED",
	}
	for _, d := range []Dialect{PostgresDialect, MySQLDialect, {}} {
		for lock, clause := range want {
			got, err := d.RowLockClause(lock)
			if err != nil || got != clause {
				t.Fatalf("%s lock %d = %q, %v; want %q", d.Effective().Engine, lock, got, err, clause)
			}
		}
	}
	for lock := range want {
		got, err := SQLiteDialect.RowLockClause(lock)
		switch lock {
		case RowLockNone, RowLockUpdate, RowLockShare:
			if err != nil || got != "" {
				t.Fatalf("sqlite lock %d = %q, %v; want no clause", lock, got, err)
			}
		default:
			if !errors.Is(err, ErrCapabilityRequired) || got != "" {
				t.Fatalf("sqlite wait option %d = %q, %v; want ErrCapabilityRequired", lock, got, err)
			}
		}
	}
	for _, d := range []Dialect{PostgresDialect, MySQLDialect, SQLiteDialect} {
		if _, err := d.RowLockClause(RowLock(200)); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("unknown lock accepted on %s: %v", d.Engine, err)
		}
	}
	oracle := Dialect{Engine: "oracle", Placeholder: PostgresDialect.Placeholder, Identifier: PostgresDialect.Identifier}
	if _, err := oracle.RowLockClause(RowLockUpdate); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("unsupported engine = %v", err)
	}
	if RowLock(200).Valid() || !RowLockShareSkipLocked.Valid() {
		t.Fatal("RowLock.Valid mismatch")
	}
}

type lockRecord struct{}

var lockMeta = MustEntityMeta[lockRecord](EntityConfig{Table: "scoped_records", AllowedSorts: map[string]string{"id": "id"}})

func TestLockedSelectSQLAcrossEngines(t *testing.T) {
	ctx := trustedContext(t, "t-1")
	byID := func(w *WhereBuilder) { w.Eq("id", "r1") }
	pg, _, err := lockMeta.Select("value").Where(byID).OrderBy("id", false).Page(10, 5).ForUpdate().Build(ctx, PostgresDialect)
	if err != nil || !strings.HasSuffix(pg, `LIMIT $5 OFFSET $6 FOR UPDATE`) {
		t.Fatalf("postgres locked select = %q, %v", pg, err)
	}
	my, _, err := lockMeta.Select("value").Where(byID).ForShareSkipLocked().Build(ctx, MySQLDialect)
	if err != nil || !strings.HasSuffix(my, "LIMIT ? FOR SHARE SKIP LOCKED") {
		t.Fatalf("mysql locked select = %q, %v", my, err)
	}
	for name, sel := range map[string]*EntitySelect[lockRecord]{
		"update-nowait":      lockMeta.Select("value").ForUpdateNoWait(),
		"share-nowait":       lockMeta.Select("value").ForShareNoWait(),
		"update-skip-locked": lockMeta.Select("value").ForUpdateSkipLocked(),
	} {
		got, _, err := sel.Build(ctx, PostgresDialect)
		if err != nil || !strings.Contains(got, " FOR ") {
			t.Fatalf("postgres %s = %q, %v", name, got, err)
		}
		if _, _, err := sel.Build(ctx, SQLiteDialect); !errors.Is(err, ErrCapabilityRequired) {
			t.Fatalf("sqlite %s = %v, want ErrCapabilityRequired", name, err)
		}
	}
	sq, _, err := lockMeta.Select("value").ForShare().Build(ctx, SQLiteDialect)
	if err != nil || strings.Contains(sq, "FOR") {
		t.Fatalf("sqlite shared select must render no clause: %q, %v", sq, err)
	}
	if _, _, err := lockMeta.Select("value").WithLock(RowLock(99)).Build(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("invalid lock = %v", err)
	}
	locked := QuerySpec{Table: "scoped_records", Lock: RowLockUpdate}
	if _, _, err := locked.BuildCount(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("locked COUNT = %v", err)
	}
	// Owner isolation is still enforced before any lock.
	if _, _, err := lockMeta.Select("value").ForUpdate().Build(context.Background(), PostgresDialect); err == nil {
		t.Fatal("locked select without trusted scope accepted")
	}
}

func openSQLiteDialect(t *testing.T, key string) *SQLResource {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), key+".db")+"?_journal_mode=WAL&_busy_timeout=300")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(4)
	r, err := NewSQLResource(db, SQLConfig{
		Backend:       "sqlite",
		Key:           key,
		Capabilities:  sqliteTestCapabilities(),
		Dialect:       SQLiteDialect,
		Isolation:     func(uow.Isolation) (sql.IsolationLevel, error) { return sql.LevelDefault, nil },
		CommitOutcome: func(error) uow.Outcome { return uow.Unknown },
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestLockedQueryRequiresReadWriteUOW proves the helpers route locked selects
// through the write guard: SQLite renders no lock clause, so the ReadWrite
// requirement is the only signal of the lock intent.
func TestLockedQueryRequiresReadWriteUOW(t *testing.T) {
	r := openSQLiteDialect(t, "rowlock")
	setupFixture(t, r)
	m := newManager(t, r)
	ctx := trustedContext(t, "tenant-a")
	store := fixtureStore{dialect: SQLiteDialect, table: "scoped_records"}
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := Current(c)
		if err != nil {
			return err
		}
		return store.Insert(c, ex, "r1", 41)
	}); err != nil {
		t.Fatal(err)
	}
	byID := func(w *WhereBuilder) { w.Eq("id", "r1") }

	var v int64
	if err := lockMeta.Select("value").Where(byID).ForUpdate().QueryRow(ctx, SQLiteDialect).Scan(&v); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("locked QueryRow outside UOW = %v, want ErrRequired", err)
	}
	if _, err := lockMeta.Select("value").Where(byID).ForUpdate().Query(ctx, SQLiteDialect); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("locked Query outside UOW = %v, want ErrRequired", err)
	}
	if err := lockMeta.Select("value").Where(byID).ForUpdateNoWait().QueryRow(ctx, SQLiteDialect).Scan(&v); !errors.Is(err, ErrCapabilityRequired) {
		t.Fatalf("sqlite NOWAIT QueryRow = %v", err)
	}
	if _, err := lockMeta.Select("value").Where(byID).ForUpdateNoWait().Query(ctx, SQLiteDialect); !errors.Is(err, ErrCapabilityRequired) {
		t.Fatalf("sqlite NOWAIT Query = %v", err)
	}

	// ReadOnly UOW: unlocked reads work, locked reads fail closed.
	err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		if err := lockMeta.Select("value").Where(byID).QueryRow(c, SQLiteDialect).Scan(&v); err != nil || v != 41 {
			t.Fatalf("unlocked read-only QueryRow = %d, %v", v, err)
		}
		rows, err := lockMeta.Select("value").Where(byID).Query(c, SQLiteDialect)
		if err != nil {
			t.Fatalf("unlocked read-only Query: %v", err)
		}
		rows.Close()
		return lockMeta.Select("value").Where(byID).ForShare().QueryRow(c, SQLiteDialect).Scan(&v)
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("locked read in ReadOnly UOW = %v, want ErrReadOnly", err)
	}
	err = m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		_, err := lockMeta.Select("value").Where(byID).ForUpdate().Query(c, SQLiteDialect)
		return err
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("locked Query in ReadOnly UOW = %v, want ErrReadOnly", err)
	}

	// ReadWrite UOW: locked single-row and cursor reads succeed.
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if err := lockMeta.Select("value").Where(byID).ForUpdate().QueryRow(c, SQLiteDialect).Scan(&v); err != nil || v != 41 {
			t.Fatalf("locked QueryRow = %d, %v", v, err)
		}
		rows, err := lockMeta.Select("value").Where(byID).ForShare().Query(c, SQLiteDialect)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			n++
		}
		if n != 1 {
			t.Fatalf("locked Query rows = %d", n)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	requireIdlePool(t, r)
}

func TestAdmitRowLockAndAdvisoryCapabilities(t *testing.T) {
	pg := Capabilities{Backend: "postgres", RowLockWaitOptions: true, TransactionAdvisoryLock: true}
	my := Capabilities{Backend: "mysql", RowLockWaitOptions: true}
	sq := Capabilities{Backend: "sqlite"}
	if err := Admit(pg, Requirements{RowLockWaitOptions: true, TransactionAdvisoryLock: true}); err != nil {
		t.Fatal(err)
	}
	if err := Admit(my, Requirements{RowLockWaitOptions: true}); err != nil {
		t.Fatal(err)
	}
	if err := Admit(my, Requirements{TransactionAdvisoryLock: true}); !errors.Is(err, ErrCapabilityRequired) || !strings.Contains(err.Error(), "transaction-advisory-lock") {
		t.Fatalf("mysql advisory admitted: %v", err)
	}
	if err := Admit(sq, Requirements{RowLockWaitOptions: true}); !errors.Is(err, ErrCapabilityRequired) || !strings.Contains(err.Error(), "row-lock-wait-options") {
		t.Fatalf("sqlite wait options admitted: %v", err)
	}
}
