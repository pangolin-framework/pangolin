//go:build integration

package databasecontracts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func sqliteWriterFixture(t *testing.T, query string) (*sqlite.Resource, uow.UnitOfWorkManager) {
	t.Helper()
	db, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "writer.db") + query, MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Pool().Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.Pool().Exec("CREATE TABLE writes (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	m, err := uow.NewManager(db, uow.DefaultOptions{
		DefaultTimeout: 12 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	return db, m
}

func insertMarker(ctx context.Context, id int) error {
	ex, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = ex.Exec(ctx, "INSERT INTO writes VALUES (?)", id)
	return err
}

// A26. The parent keeps SQLite's writer lock even when the child targets
// a different row. Check both the elapsed time and the committed state.
func TestSQLiteParentWriter(t *testing.T) {
	for _, size := range []int{1, 2} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			db, m := sqliteWriterFixture(t, "")
			db.Pool().SetMaxOpenConns(size)
			err := m.Within(binding(t, "tenant-a"), uow.Options{Mode: uow.ReadWrite}, func(parent context.Context) error {
				if err := insertMarker(parent, 1); err != nil {
					return err
				}
				start := time.Now()
				err := m.Within(parent, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew, Timeout: 8 * time.Second}, func(child context.Context) error {
					t.Fatal("entered child while parent owns writer")
					return nil
				})
				elapsed := time.Since(start)
				t.Logf("writer conflict in %v: %v", elapsed, err)
				var failure uow.Error
				if !errors.Is(err, uow.ErrSQLiteWriterConflict) || !errors.As(err, &failure) || failure.Code() != "UOW_SQLITE_WRITER_CONFLICT" || elapsed >= 100*time.Millisecond {
					return fmt.Errorf("expected immediate writer refusal: %w", err)
				}
				return insertMarker(parent, 3)
			})
			if err != nil {
				t.Fatal(err)
			}
			var rows, sum int
			if err := db.Pool().QueryRow("SELECT count(*),sum(id) FROM writes").Scan(&rows, &sum); err != nil || rows != 2 || sum != 4 {
				t.Fatalf("parent should commit markers 1 and 3 only: rows=%d sum=%d err=%v", rows, sum, err)
			}
		})
	}
}

// A31. The insert is visible on the same transaction before SaveChanges.
// A second connection must not see it after flushing, or after rollback.
func TestSQLiteFlushVisibility(t *testing.T) {
	db, m := sqliteWriterFixture(t, "")
	ctx := binding(t, "tenant-a")
	observer, err := db.Pool().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	checkEmpty := func() error {
		var n int
		if err := observer.QueryRowContext(ctx, "SELECT count(*) FROM writes").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("observer saw %d rows", n)
		}
		return nil
	}
	rollback := errors.New("rollback")
	err = m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if err := insertMarker(work, 1); err != nil {
			return err
		}
		ex, err := database.Current(work)
		if err != nil {
			return err
		}
		var n int
		if err := ex.QueryRow(work, "SELECT count(*) FROM writes").Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("before flush: got %d rows", n)
		}
		sc, ok := uow.Current(work)
		if !ok {
			return uow.ErrRequired
		}
		if err := sc.SaveChanges(work); err != nil {
			return err
		}
		if err := checkEmpty(); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := checkEmpty(); err != nil {
		t.Fatal(err)
	}
}

// Compare Required with RequiresNew when the parent has already written.
// Both inserts run, but neither is independent of the parent's outcome.
func TestSQLiteRequiredAfterWrite(t *testing.T) {
	db, m := sqliteWriterFixture(t, "")
	rollback := errors.New("rollback parent")
	opts := uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}
	err := m.Within(binding(t, "tenant-a"), opts, func(parent context.Context) error {
		if err := insertMarker(parent, 1); err != nil {
			return err
		}
		if err := m.Within(parent, opts, func(child context.Context) error { return insertMarker(child, 2) }); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("parent error=%v", err)
	}
	var n int
	if err := db.Pool().QueryRow("SELECT count(*) FROM writes").Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after rollback=%d err=%v", n, err)
	}
}

func TestSQLiteReadOnlyBoundary(t *testing.T) {
	db, m := sqliteWriterFixture(t, "")
	for _, req := range []database.Requirements{{RowLevelSecurity: true}, {TransactionReadOnly: true}} {
		if err := database.Admit(db.Capabilities(), req); !errors.Is(err, database.ErrCapabilityRequired) {
			t.Fatalf("requirement %+v: %v", req, err)
		}
	}
	ctx := binding(t, "tenant-a")
	err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(work context.Context) error { return insertMarker(work, 1) })
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("expected read-only rejection: %v", err)
	}

	// Control on the pinned driver, with no framework write check.
	tx, err := db.Pool().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO writes VALUES (2)"); err != nil {
		t.Fatalf("driver read-only behavior changed: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Pool().QueryRow("SELECT count(*) FROM writes").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected writes=%d err=%v", n, err)
	}
}

func TestSQLiteWriterReturningAndAncestry(t *testing.T) {
	for _, kind := range []string{"file", "wrapped", "memory"} {
		t.Run(kind, func(t *testing.T) {
			r, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "parent.db"), Memory: kind == "memory", MaxOpen: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Pool().Close()
			if kind == "wrapped" {
				r, err = sqlite.Wrap(r.Pool(), "sqlite")
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err = r.Pool().Exec("CREATE TABLE writes (id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			m, err := uow.NewManager(r, uow.DefaultOptions{DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, DefaultIsolation: uow.Serializable, MaxRequiresNewDepth: 3})
			if err != nil {
				t.Fatal(err)
			}
			bound := binding(t, "tenant-a")
			for i := 1; i <= 2; i++ {
				err = m.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
					x, e := database.Current(c)
					if e != nil {
						return e
					}
					var n int
					const query = "INSERT INTO writes VALUES (?) RETURNING id"
					if i == 1 {
						e = x.QueryRowWrite(c, query, i).Scan(&n)
					} else {
						rows, err := x.QueryWrite(c, query, i)
						if err != nil {
							return err
						}
						if rows.Next() {
							e = rows.Scan(&n)
						}
						rows.Close()
						if rows.Err() != nil {
							return rows.Err()
						}
					}
					if e != nil || n != i {
						return fmt.Errorf("RETURNING %d: %v", n, e)
					}
					return m.Within(c, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew, Transaction: uow.Transactional}, func(ro context.Context) error {
						e := m.Within(ro, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(context.Context) error { t.Fatal("child writer admitted"); return nil })
						if !errors.Is(e, uow.ErrSQLiteWriterConflict) {
							return fmt.Errorf("ancestor conflict lost: %v", e)
						}
						return nil
					})
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
