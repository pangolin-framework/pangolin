package postgres

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubUOWTx struct{}

func (stubUOWTx) Prepare(context.Context) error  { return nil }
func (stubUOWTx) Commit(context.Context) error   { return nil }
func (stubUOWTx) Rollback(context.Context) error { return nil }
func (stubUOWTx) Release(context.Context) error  { return nil }

type stubNonPgResource struct{}

func (stubNonPgResource) DatabaseKey() string       { return "stub-non-pg" }
func (stubNonPgResource) RequiresTransaction() bool { return true }
func (stubNonPgResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, stubUOWTx{}, nil
}

type stubPgxRow struct {
	rev int64
	err error
}

func (r stubPgxRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) > 0 {
		if ptr, ok := dest[0].(*int64); ok {
			*ptr = r.rev
		}
	}
	return nil
}

func TestAuthorityCheckGuardsAndCheckRow(t *testing.T) {
	ctx := context.Background()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Input guards fail closed with scope.ErrDenied.
	if _, err := (Authority{}).Check(ctx, alice, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil pool: %v", err)
	}
	if _, err := (Authority{}).Check(nil, alice, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil ctx: %v", err)
	}
	if _, err := (Authority{}).Check(ctx, scope.PrincipalRef{Kind: "bot", ID: "alice"}, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("invalid principal kind: %v", err)
	}
	if _, err := (Authority{}).Check(ctx, alice, " t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("untrimmed tenant: %v", err)
	}
	if _, err := (Authority{}).Check(ctx, scope.PrincipalRef{Kind: "user", ID: "alice "}, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("untrimmed principal ID: %v", err)
	}

	// checkRow paths: no rows -> ErrDenied, query error -> ErrAuthorityUnavailable, rev<=0 -> ErrAuthorityUnavailable, rev>0 -> string.
	if _, err := checkRow(stubPgxRow{err: pgx.ErrNoRows}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ErrNoRows: %v", err)
	}
	boom := errors.New("connection refused")
	if _, err := checkRow(stubPgxRow{err: boom}); !errors.Is(err, scope.ErrAuthorityUnavailable) || !errors.Is(err, boom) {
		t.Fatalf("scan err: %v", err)
	}
	if _, err := checkRow(stubPgxRow{rev: 0}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("rev 0: %v", err)
	}
	if _, err := checkRow(stubPgxRow{rev: -3}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("rev -3: %v", err)
	}
	if rev, err := checkRow(stubPgxRow{rev: 42}); err != nil || rev != "42" {
		t.Fatalf("rev 42: rev=%q err=%v", rev, err)
	}

	// Exercise non-nil pgxpool.Pool QueryRow path with pre-canceled context -> ErrAuthorityUnavailable.
	cfg, err := pgxpool.ParseConfig("postgres://user:pass@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := (Authority{Pool: pool}).Check(canceled, alice, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("pool canceled QueryRow: expected ErrAuthorityUnavailable, got %v", err)
	}

	// P2 #8: Active same-tenant UOW checks pgexec.Current(ctx, false):
	// - When bound to t1 outside a UOW (uow.ErrRequired), falls back cleanly to pool.QueryRow.
	// - When inside a UOW whose resource is not postgres (uow.ErrResourceMismatch), fails closed with ErrAuthorityUnavailable.
	res := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	})
	boundCanceled, err := res.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	bc, bcCancel := context.WithCancel(boundCanceled)
	bcCancel()
	if _, err := (Authority{Pool: pool}).Check(bc, alice, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("bound non-UOW fallback: expected ErrAuthorityUnavailable, got %v", err)
	}
	mgr, err := uow.NewManager(stubNonPgResource{}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 1, DefaultIsolation: uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(boundCanceled, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		_, checkErr := (Authority{Pool: pool}).Check(txCtx, alice, "t1")
		if !errors.Is(checkErr, scope.ErrAuthorityUnavailable) || !errors.Is(checkErr, uow.ErrResourceMismatch) {
			t.Fatalf("non-pg UOW Check = %v, want ErrAuthorityUnavailable+ErrResourceMismatch", checkErr)
		}
		return nil
	}); err != nil && !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("Within unexpected err: %v", err)
	}

	// Verify embedded migration file exists.
	entries, err := fs.ReadDir(Migrations, "migrations")
	if err != nil || len(entries) == 0 {
		t.Fatalf("Migrations missing: %v %v", entries, err)
	}
}
