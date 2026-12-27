package objectlocking_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectlocking"
	oldb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type staticAuthz struct{ err error }

func (a staticAuthz) Authorize(context.Context, string) error { return a.err }

func TestUC_OL_01_OptimisticVersionAndLeaseFencing(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
			ucharness.ObjectLockingMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		store, err := oldb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		rec := audit.NewRecorder(env.Dialect)
		rec.Clock = clk
		svc, err := objectlocking.NewService(store, objectlocking.WithClock(clk), objectlocking.WithAuditRecorder(rec))
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		bind := func(tenant, user string) context.Context {
			idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
			}
			sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
			c, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
			return c
		}
		aliceCtx := bind("t-alpha", "alice")
		bobCtx := bind("t-alpha", "bob")
		betaCtx := bind("t-beta", "carol")

		t.Run("happy-exclusive-acquire-verify-refresh-release", func(t *testing.T) {
			tgt := objectlocking.Target{ObjectType: "contract", ObjectID: "c-101"}
			var tok string
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, raw, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "drafting")
				tok = raw
				return aErr
			}); err != nil {
				t.Fatal(err)
			}
			// Read as the application role outside a UOW. A missing PostgreSQL
			// RLS scope must not turn a committed lock into an unlocked object.
			if _, found, err := store.Get(betaCtx, tgt); err != nil || found {
				t.Fatalf("foreign lock visible: found=%v err=%v", found, err)
			}
			if lock, found, err := store.Get(bobCtx, tgt); err != nil || !found || lock.Holder.ID != "alice" {
				t.Fatalf("same-scope lock lookup: found=%v holder=%q err=%v", found, lock.Holder.ID, err)
			}
			if err := svc.VerifyWrite(aliceCtx, tgt, ""); !errors.Is(err, objectlocking.ErrLocked) {
				t.Fatalf("missing token VerifyWrite = %v, want ErrLocked", err)
			}
			if err := svc.VerifyWrite(objectlocking.WithToken(aliceCtx, tok), tgt, ""); err != nil {
				t.Fatalf("valid token VerifyWrite failed: %v", err)
			}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if _, err := svc.Refresh(txCtx, tgt, tok, 10*time.Minute); err != nil {
					return err
				}
				return svc.Release(txCtx, tgt, tok)
			}); err != nil {
				t.Fatal(err)
			}
			if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_objectlocking", "locks"),
				fmt.Sprintf("tenant_id = %s AND object_id = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "c-101",
			); cnt != 0 {
				t.Fatalf("observer lock count after release = %d, want 0", cnt)
			}
		})

		t.Run("negative-contention-wrong-token-and-cross-scope-isolation", func(t *testing.T) {
			tgt := objectlocking.Target{ObjectType: "contract", ObjectID: "c-102"}
			var tok string
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, raw, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "review")
				tok = raw
				return aErr
			}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, _, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "steal")
				return aErr
			}); !errors.Is(err, objectlocking.ErrLocked) {
				t.Fatalf("contended Acquire = %v, want ErrLocked", err)
			}
			if err := svc.VerifyWrite(bobCtx, tgt, "wrong-token"); !errors.Is(err, objectlocking.ErrLocked) {
				t.Fatalf("wrong token = %v, want ErrLocked", err)
			}
			// Cross-tenant scope acquires same object_id independently.
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, _, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "beta-edit")
				return aErr
			}); err != nil {
				t.Fatalf("cross-tenant Acquire failed: %v", err)
			}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return svc.Release(txCtx, tgt, tok)
			}); err != nil {
				t.Fatal(err)
			}
		})

		t.Run("boundary-expiry-takeover-and-audited-break", func(t *testing.T) {
			tgt := objectlocking.Target{ObjectType: "contract", ObjectID: "c-103"}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, _, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "hold")
				return aErr
			}); err != nil {
				t.Fatal(err)
			}
			clk.Advance(6 * time.Minute)
			var bobTok string
			if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, raw, aErr := svc.Acquire(txCtx, tgt, 5*time.Minute, "takeover")
				bobTok = raw
				return aErr
			}); err != nil {
				t.Fatalf("expired lease takeover failed: %v", err)
			}
			if lock, found, err := store.Get(bobCtx, tgt); err != nil || !found || lock.Holder.ID != "bob" || lock.Reason != "takeover" {
				t.Fatalf("takeover read: found=%v holder=%q reason=%q err=%v", found, lock.Holder.ID, lock.Reason, err)
			}
			if err := svc.VerifyWrite(bobCtx, tgt, ""); !errors.Is(err, objectlocking.ErrLocked) {
				t.Fatalf("missing takeover token = %v, want ErrLocked", err)
			}
			if err := svc.VerifyWrite(bobCtx, tgt, bobTok); err != nil {
				t.Fatalf("takeover token invalid: %v", err)
			}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return svc.Break(txCtx, staticAuthz{}, "contract.lock.break", tgt, "incident")
			}); err != nil {
				t.Fatalf("audited Break failed: %v", err)
			}
			if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
				fmt.Sprintf("tenant_id = %s AND action = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "objectlock.break",
			); cnt != 1 {
				t.Fatalf("observer objectlock.break audit count = %d, want 1", cnt)
			}
		})
	})
}
