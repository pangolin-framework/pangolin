package objectlocking_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	ol "github.com/pangolin-framework/pangolin/modules/objectlocking"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowOLAuthz struct{}

func (allowOLAuthz) Authorize(context.Context, string) error { return nil }

type stubOLStore struct {
	lock *ol.Lock
}

func (s *stubOLStore) Acquire(_ context.Context, l ol.Lock, now time.Time) (bool, error) {
	if s.lock != nil && s.lock.ExpiresAt.After(now) {
		return false, nil
	}
	cp := l
	s.lock = &cp
	return true, nil
}
func (s *stubOLStore) Get(context.Context, ol.Target) (ol.Lock, bool, error) {
	if s.lock == nil {
		return ol.Lock{}, false, nil
	}
	return *s.lock, true, nil
}
func (s *stubOLStore) Refresh(_ context.Context, _ ol.Target, hash string, now, exp time.Time) (ol.Lock, error) {
	if s.lock == nil || s.lock.TokenHash != hash || !s.lock.ExpiresAt.After(now) {
		return ol.Lock{}, ol.ErrLocked
	}
	s.lock.ExpiresAt = exp
	return *s.lock, nil
}
func (s *stubOLStore) Release(_ context.Context, _ ol.Target, hash string) error {
	if s.lock != nil && s.lock.TokenHash == hash {
		s.lock = nil
	}
	return nil
}
func (s *stubOLStore) ForceBreak(context.Context, ol.Target) (ol.Lock, bool, error) {
	if s.lock == nil {
		return ol.Lock{}, false, nil
	}
	cp := *s.lock
	s.lock = nil
	return cp, true, nil
}

func TestObjectLockingCoverage(t *testing.T) {
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(ol.ErrLocked, &coded) || coded.HTTPStatus() != http.StatusLocked || coded.Code() == "" || ol.ErrLocked.Error() == "" {
		t.Fatal("ErrLocked contract mismatch")
	}
	if _, err := ol.NewService(nil); !errors.Is(err, ol.ErrInvalid) {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ol.WithToken(nil, "x") != nil {
		t.Fatal("WithToken(nil)")
	}
	if _, ok := ol.TokenFromContext(ol.WithToken(ctx, "  ")); ok {
		t.Fatal("empty token should be absent")
	}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	st := &stubOLStore{}
	hookCalled := false
	svc, err := ol.NewService(st,
		ol.WithClock(clk),
		ol.WithAuditRecorder(audit.NewRecorder(dbport.SQLiteDialect)),
		ol.WithBreakHook(func(context.Context, ol.Lock, scope.PrincipalRef, string) error { hookCalled = true; return nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ol_cov.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"audit":       audit.MigrationsFor(dbport.EngineSQLite),
		"audit-chain": audit.ChainMigrationsFor(dbport.EngineSQLite),
	}), 0, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "audit-chain", DependsOn: []string{"audit"}, Directory: "audit-chain"},
	}); err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	tgt := ol.Target{ObjectType: "doc", ObjectID: "d1"}

	if _, _, err := svc.Acquire(ctx, tgt, time.Minute, "r"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.Acquire(aCtx, ol.Target{}, time.Minute, "r"); !errors.Is(err, ol.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		// VerifyWrite passes when unlocked.
		if err := svc.VerifyWrite(uCtx, tgt, ""); err != nil {
			return err
		}
		// Bypass context allows writes without token.
		if _, ok := ol.BypassFromContext(ol.WithSystemBypass(uCtx, "admin")); !ok {
			t.Fatal("expected bypass marker")
		}
		if err := svc.VerifyWrite(ol.WithSystemBypass(uCtx, "admin"), tgt, ""); err != nil {
			return err
		}
		_, tok, err := svc.Acquire(uCtx, tgt, 5*time.Minute, "edit")
		if err != nil {
			return err
		}
		// Acquire with ttl <= 0 and > MaxTTL clamps cleanly.
		if err := svc.Release(uCtx, tgt, tok); err != nil {
			return err
		}
		_, tok, err = svc.Acquire(uCtx, tgt, 0, "default")
		if err != nil {
			return err
		}
		if _, err := svc.Refresh(uCtx, tgt, tok, 0); err != nil {
			return err
		}
		if _, err := svc.Refresh(uCtx, tgt, tok, 999*time.Hour); err != nil {
			return err
		}
		// Double acquire while active fails.
		if _, _, err := svc.Acquire(uCtx, tgt, 999*time.Hour, "steal"); !errors.Is(err, ol.ErrLocked) {
			t.Fatalf("double Acquire = %v", err)
		}
		// Wrong token fails VerifyWrite, right token passes via ambient context.
		if err := svc.VerifyWrite(uCtx, tgt, "wrong"); !errors.Is(err, ol.ErrLocked) {
			t.Fatalf("wrong VerifyWrite = %v", err)
		}
		if err := svc.VerifyWrite(ol.WithToken(uCtx, tok), tgt, ""); err != nil {
			t.Fatalf("ambient VerifyWrite = %v", err)
		}
		if _, err := svc.Refresh(uCtx, tgt, tok, 10*time.Minute); err != nil {
			return err
		}
		if err := svc.Release(uCtx, tgt, tok); err != nil {
			return err
		}
		// Invalid Refresh/Release/VerifyWrite/Break args.
		if _, err := svc.Refresh(uCtx, tgt, "", time.Minute); !errors.Is(err, ol.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.Release(uCtx, tgt, ""); !errors.Is(err, ol.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.VerifyWrite(uCtx, ol.Target{}, ""); !errors.Is(err, ol.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.Break(uCtx, nil, "p", tgt, "r"); !errors.Is(err, ol.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.Break(ctx, allowOLAuthz{}, "p", tgt, "r"); !errors.Is(err, scope.ErrDenied) {
			t.Fatal(err)
		}
		clause, args := ol.EntityLockWhereClause(dbport.SQLiteDialect, clk.Now(), "h1", 2)
		if clause == "" || len(args) != 2 {
			t.Fatalf("EntityLockWhereClause = (%q, %v)", clause, args)
		}
		// Re-acquire and Break with audit + hook.
		if _, _, err := svc.Acquire(uCtx, tgt, 5*time.Minute, "edit"); err != nil {
			return err
		}
		if err := svc.Break(uCtx, allowOLAuthz{}, "doc.lock.break", tgt, "emergency"); err != nil || !hookCalled {
			t.Fatalf("Break = (%v, hook=%v)", err, hookCalled)
		}
		if err := svc.Break(uCtx, allowOLAuthz{}, "doc.lock.break", tgt, "missing"); !errors.Is(err, ol.ErrNotFound) {
			t.Fatalf("Break missing = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Break outside UOW fails.
	if err := svc.Break(aCtx, allowOLAuthz{}, "p", tgt, "r"); err == nil {
		t.Fatal("Break outside UOW must fail")
	}
	// Expired lock allows VerifyWrite.
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _, _ = svc.Acquire(uCtx, tgt, time.Minute, "short")
		clk.Advance(2 * time.Minute)
		if err := svc.VerifyWrite(uCtx, tgt, ""); err != nil {
			t.Fatalf("expired VerifyWrite = %v", err)
		}
		return nil
	})
}
