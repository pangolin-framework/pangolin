package postgres

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/security/scope"
)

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

	// Verify embedded migration file exists.
	entries, err := fs.ReadDir(Migrations, "migrations")
	if err != nil || len(entries) == 0 {
		t.Fatalf("Migrations missing: %v %v", entries, err)
	}
}
