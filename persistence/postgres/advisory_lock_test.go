package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func TestAdvisoryXactKeyDeterministicAndLengthPrefixed(t *testing.T) {
	if AdvisoryXactKey("orders", "42") != AdvisoryXactKey("orders", "42") {
		t.Fatal("AdvisoryXactKey is not deterministic")
	}
	if AdvisoryXactKey("a", "bc") == AdvisoryXactKey("ab", "c") {
		t.Fatal("namespace/key boundary collision")
	}
	if AdvisoryXactKey("orders", "42") == AdvisoryXactKey("orders", "43") {
		t.Fatal("distinct keys collided")
	}
}

func TestAdvisoryXactLockFailsClosedOutsideReadWriteUOW(t *testing.T) {
	ctx := trustedContext(t)
	m := stubManager(t)
	for _, tc := range []struct{ ns, key string }{{"", "k"}, {"ns", ""}} {
		if err := AdvisoryXactLock(ctx, tc.ns, tc.key); !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("AdvisoryXactLock(%q,%q) = %v", tc.ns, tc.key, err)
		}
		if _, err := TryAdvisoryXactLock(ctx, tc.ns, tc.key); !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("TryAdvisoryXactLock(%q,%q) = %v", tc.ns, tc.key, err)
		}
	}
	//nolint:staticcheck // nil context must fail closed.
	if err := AdvisoryXactLock(nil, "ns", "k"); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("nil ctx = %v", err)
	}
	if err := AdvisoryXactLock(ctx, "ns", "k"); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("outside UOW = %v, want ErrRequired", err)
	}
	if ok, err := TryAdvisoryXactLock(ctx, "ns", "k"); ok || !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("try outside UOW = %v, %v", ok, err)
	}
	err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		return AdvisoryXactLock(c, "ns", "k")
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("read-only UOW = %v, want ErrReadOnly", err)
	}
	err = m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		_, err := TryAdvisoryXactLock(c, "ns", "k")
		return err
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("try read-only UOW = %v, want ErrReadOnly", err)
	}
	// A ReadWrite UOW without the pgx transaction never falls back to a pool.
	err = m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		return AdvisoryXactLock(c, "ns", "k")
	})
	if !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("missing pgx transaction = %v, want ErrResourceMismatch", err)
	}
}

func TestPostgresCapabilitiesAdvertiseLocking(t *testing.T) {
	caps := (&Resource{}).Capabilities()
	if err := database.Admit(caps, database.Requirements{RowLockWaitOptions: true, TransactionAdvisoryLock: true}); err != nil {
		t.Fatal(err)
	}
}
