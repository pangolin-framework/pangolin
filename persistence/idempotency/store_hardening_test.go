package idempotency_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func bindTestScope(t *testing.T, tenant, principal string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: principal}, tenant, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return ctx
}

func setupSQLiteIdempotency(t *testing.T) (*sqlite.Resource, uow.UnitOfWorkManager, *idempotency.Store) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "idem.db"),
		MaxOpen: 4,
		Key:     "idem-sqlite",
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	src := migration.JoinFS(map[string]fs.FS{
		"idempotency": idempotency.MigrationsFor(database.EngineSQLite),
	})
	runner, err := migration.New(res.Pool(), database.SQLiteDialect, src, 3300001, 3300001)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "idempotency", Directory: "idempotency"},
	}); err != nil {
		t.Fatalf("migration Apply: %v", err)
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

	plain := func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	store, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 1024,
		RetryWindow:  time.Hour,
		Retention:    24 * time.Hour,
		Protect:      plain,
		Unprotect:    plain,
		Dialect:      database.SQLiteDialect,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("idempotency.New: %v", err)
	}
	return res, mgr, store
}

func TestMigrationsForAllEnginesIncludesMySQL4800018(t *testing.T) {
	for _, engine := range []database.Engine{
		database.EnginePostgres,
		database.EngineMySQL,
		database.EngineSQLite,
		database.Engine("other"),
	} {
		fsys := idempotency.MigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
	mysqlFS := idempotency.MigrationsFor(database.EngineMySQL)
	raw, err := fs.ReadFile(mysqlFS, "4800018_idempotency_v051.sql")
	if err != nil {
		t.Fatalf("missing 4800018_idempotency_v051.sql: %v", err)
	}
	if !strings.Contains(string(raw), "utf8mb4_bin") || !strings.Contains(string(raw), "pangolin_idempotency_results") {
		t.Fatalf("unexpected 4800018 content: %s", string(raw))
	}
}

func TestIdempotencySchemaBoundsAndEndToEndLifecycle(t *testing.T) {
	plain := func(b []byte) ([]byte, error) { return b, nil }
	allow := func(context.Context, string) error { return nil }

	// MaxKeyBytes > 128 rejected to prevent MySQL INSERT IGNORE silent truncation.
	if _, err := idempotency.New(idempotency.Config{
		MaxKeyBytes: 129, MaxBodyBytes: 1024, RetryWindow: time.Hour, Retention: time.Hour, Protect: plain, Unprotect: plain,
	}, allow); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("MaxKeyBytes=129 accepted: %v", err)
	}

	res, mgr, store := setupSQLiteIdempotency(t)
	ctx := bindTestScope(t, "tenant-a", "alice")

	// Oversized operation (>128) rejected before touching DB.
	if _, _, err := store.Execute(ctx, strings.Repeat("o", 129), "k1", []byte(`{}`), func(context.Context) ([]byte, error) {
		t.Fatal("oversized operation ran work")
		return nil, nil
	}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("oversized operation accepted: %v", err)
	}
	// Oversized tenant/principal ID (>128) rejected before touching DB.
	bigCtx := bindTestScope(t, strings.Repeat("t", 129), "alice")
	if _, err := store.Query(bigCtx, "op", "k1"); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("oversized tenant accepted: %v", err)
	}

	// 1. Query unknown key -> State "unknown".
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "books.create", "key-1")
		if err != nil || q.State != "unknown" {
			t.Fatalf("unknown Query: %+v err=%v", q, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Query unknown UOW: %v", err)
	}

	// 2. First Execute runs work and commits.
	workCalls := 0
	err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		out, replayed, err := store.Execute(txCtx, "books.create", "key-1", []byte(`{"b":2,"a":1}`), func(context.Context) ([]byte, error) {
			workCalls++
			return []byte(`{"id":"book-1"}`), nil
		})
		if err != nil || replayed || string(out) != `{"id":"book-1"}` {
			t.Fatalf("first Execute: out=%q replayed=%v err=%v", out, replayed, err)
		}
		return nil
	})
	if err != nil || workCalls != 1 {
		t.Fatalf("first UOW: err=%v calls=%d", err, workCalls)
	}

	// 3. Replay with equivalent canonical JSON returns cached result without calling work.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		out, replayed, err := store.Execute(txCtx, "books.create", "key-1", []byte(`{"a":1,"b":2}`), func(context.Context) ([]byte, error) {
			t.Fatal("work should not re-run on replay")
			return nil, nil
		})
		if err != nil || !replayed || string(out) != `{"id":"book-1"}` {
			t.Fatalf("replay Execute: out=%q replayed=%v err=%v", out, replayed, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("replay UOW: %v", err)
	}

	// 4. Query succeeded key returns Payload.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "books.create", "key-1")
		if err != nil || q.State != "succeeded" || string(q.Payload) != `{"id":"book-1"}` {
			t.Fatalf("succeeded Query: %+v err=%v", q, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Query succeeded UOW: %v", err)
	}

	// 5. Same key with different body -> ErrConflict.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "books.create", "key-1", []byte(`{"a":999}`), func(context.Context) ([]byte, error) {
			return nil, nil
		})
		return err
	})
	if !errors.Is(err, idempotency.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// 6. Pending (in_progress) row -> Execute returns ErrInProgress, Query returns "in_progress".
	hash, _ := idempotency.CanonicalFingerprint([]byte(`{"p":1}`))
	if _, err := res.Pool().Exec(
		`INSERT INTO pangolin_idempotency_results(tenant_id,scope_kind,scope_id,principal_kind,principal_id,operation,key,fingerprint,completed,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,0,?,?)`,
		"tenant-a", "tenant", "tenant-a", "user", "alice", "books.create", "key-pending", hash,
		database.TimestampParam(database.SQLiteDialect, time.Now().UTC().Add(time.Hour)),
		database.TimestampParam(database.SQLiteDialect, time.Now().UTC()),
	); err != nil {
		t.Fatalf("insert pending: %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "books.create", "key-pending", []byte(`{"p":1}`), func(context.Context) ([]byte, error) { return nil, nil })
		return err
	})
	if !errors.Is(err, idempotency.ErrInProgress) {
		t.Fatalf("expected ErrInProgress, got %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "books.create", "key-pending")
		if err != nil || q.State != "in_progress" {
			t.Fatalf("pending Query: %+v err=%v", q, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Query pending UOW: %v", err)
	}

	// 7. Expired row -> Execute returns ErrExpired, Query returns "expired".
	if _, err := res.Pool().Exec(
		`UPDATE pangolin_idempotency_results SET expires_at = ? WHERE key = ?`,
		database.TimestampParam(database.SQLiteDialect, time.Now().UTC().Add(-time.Minute)),
		"key-1",
	); err != nil {
		t.Fatalf("expire row: %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "books.create", "key-1", []byte(`{"a":1,"b":2}`), func(context.Context) ([]byte, error) { return nil, nil })
		return err
	})
	if !errors.Is(err, idempotency.ErrExpired) {
		t.Fatalf("expected ErrExpired, got %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "books.create", "key-1")
		if err != nil || q.State != "expired" {
			t.Fatalf("expired Query: %+v err=%v", q, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Query expired UOW: %v", err)
	}

	// 8. work failure, oversized result, Protect failure, and work panic all poison UOW cleanly.
	boom := errors.New("work-failed")
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "books.create", "key-fail", []byte(`{}`), func(context.Context) ([]byte, error) {
			return nil, boom
		})
		return err
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected work error, got %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "books.create", "key-big-res", []byte(`{}`), func(context.Context) ([]byte, error) {
			return bytes.Repeat([]byte("a"), 1025), nil
		})
		return err
	})
	if !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("oversized result expected ErrOptionsInvalid, got %v", err)
	}
	protectErr := errors.New("protect-failed")
	badProtectStore, _ := idempotency.New(idempotency.Config{
		MaxKeyBytes: 128, MaxBodyBytes: 1024, RetryWindow: time.Hour, Retention: time.Hour,
		Protect:   func([]byte) ([]byte, error) { return nil, protectErr },
		Unprotect: func(b []byte) ([]byte, error) { return b, nil },
		Dialect:   database.SQLiteDialect,
	}, allow)
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := badProtectStore.Execute(txCtx, "books.create", "key-prot", []byte(`{}`), func(context.Context) ([]byte, error) {
			return []byte(`{"ok":true}`), nil
		})
		return err
	})
	if !errors.Is(err, protectErr) {
		t.Fatalf("Protect error = %v, want protectErr", err)
	}

	// Panic inside work re-panics AND rolls back UOW (pending key not persisted).
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected panic to propagate")
			}
		}()
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
			_, _, err := store.Execute(txCtx, "books.create", "key-panic", []byte(`{}`), func(context.Context) ([]byte, error) {
				panic("boom-panic")
			})
			return err
		})
	}()
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "books.create", "key-panic")
		if err != nil || q.State != "unknown" {
			t.Fatalf("panicked Execute persisted pending row: %+v err=%v", q, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify panic rollback: %v", err)
	}

	// 9. Concurrency test: N goroutines concurrently executing the same key -> exactly 1 runs work!
	var wg sync.WaitGroup
	var ran int
	var mu sync.Mutex
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				out, _, err := store.Execute(txCtx, "books.create", "key-concurrent", []byte(`{"c":1}`), func(context.Context) ([]byte, error) {
					mu.Lock()
					ran++
					mu.Unlock()
					return []byte(`{"done":true}`), nil
				})
				if err != nil {
					return err
				}
				if string(out) != `{"done":true}` {
					return errors.New("unexpected output")
				}
				return nil
			})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Execute failed: %v", err)
	}
	if ran != 1 {
		t.Fatalf("concurrent Execute ran work %d times, want 1", ran)
	}
}

// Adversarial unit tests using a controlled mock Executor to prove:
//   - UPDATE affecting 0 rows fails and poisons/rolls back UOW.
//   - Case-insensitive row collision (returning "Key-Case" when "key-case" requested)
//     fails closed with ErrConflict on Execute and State=="unknown" on Query!
type mockExec struct {
	key        string
	execFn     func(ctx context.Context, q string, args ...any) (database.ExecResult, error)
	queryRowFn func(ctx context.Context, q string, args ...any) database.Row
}

func (m *mockExec) DatabaseKey() string { return m.key }
func (m *mockExec) Exec(ctx context.Context, q string, args ...any) (database.ExecResult, error) {
	return m.execFn(ctx, q, args...)
}
func (m *mockExec) QueryRow(ctx context.Context, q string, args ...any) database.Row {
	return m.queryRowFn(ctx, q, args...)
}
func (m *mockExec) QueryRowWrite(context.Context, string, ...any) database.Row   { return nil }
func (m *mockExec) Query(context.Context, string, ...any) (database.Rows, error) { return nil, nil }
func (m *mockExec) QueryWrite(context.Context, string, ...any) (database.Rows, error) {
	return nil, nil
}

type mockRow struct{ scanFn func(...any) error }

func (r mockRow) Scan(dest ...any) error { return r.scanFn(dest...) }

type mockResource struct{ ex *mockExec }

func (r mockResource) DatabaseKey() string { return r.ex.key }
func (r mockResource) Bind(context.Context) (database.Executor, error) {
	return r.ex, nil
}
func (r mockResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return database.WithExecutor(ctx, r), mockTx{}, nil
}

type mockTx struct{}

func (mockTx) Commit(context.Context) error   { return nil }
func (mockTx) Rollback(context.Context) error { return nil }

func TestIdempotencyCompletionRowsAffectedZeroAndCaseMismatchFailClosed(t *testing.T) {
	plain := func(b []byte) ([]byte, error) { return b, nil }
	store, err := idempotency.New(idempotency.Config{
		MaxKeyBytes: 128, MaxBodyBytes: 1024, RetryWindow: time.Hour, Retention: time.Hour,
		Protect: plain, Unprotect: plain, Dialect: database.MySQLDialect,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := bindTestScope(t, "tenant-a", "alice")

	// 1. UPDATE completion returning RowsAffected == 0 MUST fail and poison enclosing UOW!
	exZeroUpdate := &mockExec{
		key: "mock-zero-upd",
		execFn: func(_ context.Context, q string, _ ...any) (database.ExecResult, error) {
			if strings.HasPrefix(q, "INSERT") {
				return database.ExecResult{RowsAffected: 1}, nil
			}
			// Simulate completion UPDATE matching 0 rows.
			return database.ExecResult{RowsAffected: 0}, nil
		},
	}
	mgr1, _ := uow.NewManager(mockResource{ex: exZeroUpdate}, uow.DefaultOptions{
		DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	err = mgr1.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		out, _, err := store.Execute(txCtx, "orders.create", "k-zero", []byte(`{}`), func(context.Context) ([]byte, error) {
			return []byte(`{"ok":1}`), nil
		})
		if err == nil || out != nil {
			t.Fatalf("expected error and nil result on 0 rows updated, got out=%v err=%v", out, err)
		}
		// Swallow error from callback to verify UOW itself was marked rollback-only!
		return nil
	})
	if !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("0-row completion UPDATE did not poison UOW: %v", err)
	}

	// 2. Case-insensitive DB returning "Key-Case" when caller asked for "key-case":
	// Execute MUST fail with ErrConflict; Query MUST return State=="unknown" (never leak payload!).
	hash, _ := idempotency.CanonicalFingerprint([]byte(`{"x":1}`))
	exCaseCollision := &mockExec{
		key: "mock-case-collision",
		execFn: func(_ context.Context, _ string, _ ...any) (database.ExecResult, error) {
			return database.ExecResult{RowsAffected: 0}, nil // simulated INSERT IGNORE collision
		},
		queryRowFn: func(_ context.Context, q string, _ ...any) database.Row {
			return mockRow{scanFn: func(dest ...any) error {
				if strings.Contains(q, "fingerprint") {
					*(dest[0].(*string)) = "tenant-a"
					*(dest[1].(*string)) = "tenant"
					*(dest[2].(*string)) = "tenant-a"
					*(dest[3].(*string)) = "user"
					*(dest[4].(*string)) = "alice"
					*(dest[5].(*string)) = "orders.create"
					*(dest[6].(*string)) = "Key-Case" // MISMATCHED CASE!
					*(dest[7].(*[]byte)) = hash
					*(dest[8].(*[]byte)) = []byte(`{"secret":"other-key"}`)
					*(dest[9].(*any)) = time.Now().UTC().Add(time.Hour)
					*(dest[10].(*any)) = true
					return nil
				}
				*(dest[0].(*string)) = "tenant-a"
				*(dest[1].(*string)) = "tenant"
				*(dest[2].(*string)) = "tenant-a"
				*(dest[3].(*string)) = "user"
				*(dest[4].(*string)) = "alice"
				*(dest[5].(*string)) = "orders.create"
				*(dest[6].(*string)) = "Key-Case" // MISMATCHED CASE!
				*(dest[7].(*[]byte)) = []byte(`{"secret":"other-key"}`)
				*(dest[8].(*any)) = time.Now().UTC().Add(time.Hour)
				*(dest[9].(*any)) = true
				return nil
			}}
		},
	}
	mgr2, _ := uow.NewManager(mockResource{ex: exCaseCollision}, uow.DefaultOptions{
		DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	err = mgr2.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		out, replayed, err := store.Execute(txCtx, "orders.create", "key-case", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
			t.Fatal("work should not run")
			return nil, nil
		})
		if !errors.Is(err, idempotency.ErrConflict) || replayed || out != nil {
			t.Fatalf("case mismatch on Execute must fail with ErrConflict: out=%v replayed=%v err=%v", out, replayed, err)
		}
		return err
	})
	if !errors.Is(err, idempotency.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	err = mgr2.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		res, err := store.Query(txCtx, "orders.create", "key-case")
		if err != nil || res.State != "unknown" || res.Payload != nil {
			t.Fatalf("case mismatch on Query leaked another key's result: %+v err=%v", res, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Query UOW: %v", err)
	}

	// 3. Error branches: canceled insert -> ErrInProgress, select scan error -> ErrInProgress,
	// bad timestamp/bool parse errors on Execute & Query, UPDATE error.
	cancelCtx, cancel := context.WithCancel(ctx)
	exErrs := &mockExec{
		key: "mock-errs",
		execFn: func(c context.Context, _ string, _ ...any) (database.ExecResult, error) {
			cancel()
			return database.ExecResult{}, errors.New("lock wait canceled")
		},
		queryRowFn: func(context.Context, string, ...any) database.Row {
			return mockRow{scanFn: func(...any) error { return errors.New("scan-boom") }}
		},
	}
	mgr3, _ := uow.NewManager(mockResource{ex: exErrs}, uow.DefaultOptions{
		DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	err = mgr3.Within(cancelCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "op", "k", []byte(`{}`), func(context.Context) ([]byte, error) { return nil, nil })
		if !errors.Is(err, idempotency.ErrInProgress) {
			t.Fatalf("canceled insert expected ErrInProgress, got %v", err)
		}
		return err
	})
	if err == nil {
		t.Fatalf("expected error on canceled insert")
	}

	exBadData := &mockExec{
		key: "mock-bad-data",
		execFn: func(_ context.Context, q string, _ ...any) (database.ExecResult, error) {
			if strings.HasPrefix(q, "INSERT") {
				return database.ExecResult{RowsAffected: 0}, nil
			}
			return database.ExecResult{}, errors.New("upd-boom")
		},
		queryRowFn: func(_ context.Context, q string, _ ...any) database.Row {
			return mockRow{scanFn: func(dest ...any) error {
				if strings.Contains(q, "fingerprint") {
					*(dest[0].(*string)) = "tenant-a"
					*(dest[1].(*string)) = "tenant"
					*(dest[2].(*string)) = "tenant-a"
					*(dest[3].(*string)) = "user"
					*(dest[4].(*string)) = "alice"
					*(dest[5].(*string)) = "op"
					*(dest[6].(*string)) = "k-bad-ts"
					*(dest[7].(*[]byte)) = hash
					*(dest[8].(*[]byte)) = nil
					*(dest[9].(*any)) = "not-a-timestamp"
					*(dest[10].(*any)) = true
					return nil
				}
				return errors.New("query-scan-err")
			}}
		},
	}
	mgr4, _ := uow.NewManager(mockResource{ex: exBadData}, uow.DefaultOptions{
		DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	_ = mgr4.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, _, err := store.Execute(txCtx, "op", "k-bad-ts", []byte(`{}`), func(context.Context) ([]byte, error) { return nil, nil }); err == nil {
			t.Fatalf("expected timestamp parse error")
		}
		return errors.New("done")
	})
	_ = mgr4.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, err := store.Query(txCtx, "op", "k-err"); err == nil {
			t.Fatalf("expected Query scan error")
		}
		return nil
	})
}

func TestIdempotencyDeterministicClockExpiry(t *testing.T) {
	_, mgr, _ := setupSQLiteIdempotency(t)
	fake := clock.NewSentinelFake()
	plain := func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
	store, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 1024,
		RetryWindow:  time.Hour,
		Retention:    2 * time.Hour,
		Protect:      plain,
		Unprotect:    plain,
		Dialect:      database.SQLiteDialect,
		Clock:        fake,
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("idempotency.New: %v", err)
	}
	ctx := bindTestScope(t, "tenant-clk", "alice")

	// Execute at SentinelTime (2099-01-01T00:00:00Z).
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		out, replayed, err := store.Execute(txCtx, "orders.create", "clk-1", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
			return []byte(`{"ok":true}`), nil
		})
		if err != nil || replayed || string(out) != `{"ok":true}` {
			t.Fatalf("Execute: out=%q replayed=%v err=%v", out, replayed, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Execute UOW: %v", err)
	}

	// Still valid before Retention elapses.
	fake.Advance(time.Hour)
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "orders.create", "clk-1")
		if err != nil || q.State != "succeeded" || string(q.Payload) != `{"ok":true}` {
			t.Fatalf("Query before expiry: %+v err=%v", q, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Query UOW: %v", err)
	}

	// Advancing past Retention expires the entry deterministically.
	fake.Advance(time.Hour)
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		q, err := store.Query(txCtx, "orders.create", "clk-1")
		if err != nil || q.State != "expired" {
			t.Fatalf("Query after expiry: %+v err=%v", q, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Query expired UOW: %v", err)
	}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, _, err := store.Execute(txCtx, "orders.create", "clk-1", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
			return nil, nil
		})
		return err
	})
	if !errors.Is(err, idempotency.ErrExpired) {
		t.Fatalf("expected ErrExpired after virtual Retention elapsed, got %v", err)
	}
}
