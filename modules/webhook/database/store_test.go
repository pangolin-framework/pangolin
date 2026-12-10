package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type uowScopeProv struct{}

func (uowScopeProv) Kinds() []string { return []string{"tenant", "org.organization"} }
func (uowScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteWebhookStore(t *testing.T) {
	if _, err := whdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"wh": whdb.MigrationsFor(d.Engine),
	}), 4700006, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := whdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	sub := webhook.Subscription{
		ID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		TargetURL: "https://example.com/hook", Events: []string{"a.b"},
		PrimarySecret: "whsec_1", SecondarySecret: "whsec_0", SecondaryExpiresAt: &exp,
		Active: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetSubscription(ctx, "t1", "tenant", "t1", "s1")
	if err != nil || !ok || got.TargetURL != sub.TargetURL {
		t.Fatalf("GetSubscription: %+v %v %v", got, ok, err)
	}
	// Cross-scope GetSubscription returns not found!
	if _, ok, err := st.GetSubscription(ctx, "t1", "org.organization", "org-2", "s1"); err != nil || ok {
		t.Fatalf("cross-scope GetSubscription leaked: %v %v", ok, err)
	}
	active, err := st.FindActiveSubscriptions(ctx, "t1", "tenant", "t1", "a.b")
	if err != nil || len(active) != 1 {
		t.Fatalf("FindActive: %+v %v", active, err)
	}
	sub.ConsecutiveFailures = 2
	if err := st.UpdateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}

	del := webhook.Delivery{
		ID: "d1", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", EventName: "a.b",
		Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
		NextAttemptAt: now, CreatedAt: now,
	}
	if err := st.EnqueueDelivery(ctx, del); err != nil {
		t.Fatal(err)
	}
	due, err := st.ListDueDeliveries(ctx, now.Add(time.Second), 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("ListDue: %+v %v", due, err)
	}
	claimed, err := st.ClaimDueDeliveries(ctx, now.Add(time.Second), now.Add(time.Minute), 10)
	if err != nil || len(claimed) != 1 || claimed[0].LeaseToken == "" {
		t.Fatalf("ClaimDueDeliveries: %+v %v", claimed, err)
	}
	// Second claim while lease active returns empty!
	claimed2, err := st.ClaimDueDeliveries(ctx, now.Add(2*time.Second), now.Add(time.Minute), 10)
	if err != nil || len(claimed2) != 0 {
		t.Fatalf("second claim during lease expected empty: %+v %v", claimed2, err)
	}
	// Validation errors on FinalizeDelivery.
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatalf("empty FinalizeDelivery = %v, want ErrInvalid", err)
	}
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: claimed[0], Now: now, Outcome: webhook.FinalizeOutcome("unknown"),
	}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatalf("unknown outcome FinalizeDelivery = %v, want ErrInvalid", err)
	}
	// RetryOnly and DeadNoBreak outcomes + missing subscription on FinalizeFailure.
	delAux := del
	delAux.ID = "d-aux"
	_ = st.EnqueueDelivery(ctx, delAux)
	claimedAux, _ := st.ClaimDueDeliveries(ctx, now.Add(time.Second), now.Add(time.Minute), 10)
	if len(claimedAux) == 1 {
		if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
			Delivery: claimedAux[0], Now: now.Add(2 * time.Second), Outcome: webhook.FinalizeRetryOnly,
		}); err != nil {
			t.Fatalf("FinalizeRetryOnly = %v", err)
		}
		claimedAux2, _ := st.ClaimDueDeliveries(ctx, now.Add(3*time.Second), now.Add(time.Minute), 10)
		if len(claimedAux2) == 1 {
			c2 := claimedAux2[0]
			c2.Status = webhook.DeliveryDead
			c2.CompletedAt = &now
			if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
				Delivery: c2, Now: now.Add(4 * time.Second), Outcome: webhook.FinalizeDeadNoBreak,
			}); err != nil {
				t.Fatalf("FinalizeDeadNoBreak = %v", err)
			}
		}
	}
	// FinalizeDelivery inside active ReadWrite UOW and ReadOnly UOW.
	uowMgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	uowSR, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	uowCtx, _ := uowSR.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	_ = uowMgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, err := st.FinalizeDelivery(txCtx, webhook.FinalizeDeliveryParams{
			Delivery: claimed[0], Now: now.Add(2 * time.Second), Outcome: webhook.FinalizeSuccess,
		}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("FinalizeDelivery in ReadOnly UOW = %v", err)
		}
		return nil
	})
	_ = uowMgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		bad := claimed[0]
		bad.LeaseToken = "mismatch-in-uow"
		_, _ = st.FinalizeDelivery(txCtx, webhook.FinalizeDeliveryParams{
			Delivery: bad, Now: now.Add(2 * time.Second), Outcome: webhook.FinalizeSuccess,
		})
		return nil
	})
	// Stale lease token MUST return ErrLeaseLost (R-05).
	stale := claimed[0]
	stale.LeaseToken = "wrong-token"
	stale.Status = webhook.DeliveryDead
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: stale, Now: now.Add(2 * time.Second), Outcome: webhook.FinalizeFailure, CircuitBreakerThreshold: 1,
	}); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("stale FinalizeDelivery = %v, want ErrLeaseLost", err)
	}
	// Expired lease with UNCHANGED token MUST return ErrLeaseLost (D-06).
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: claimed[0], Now: now.Add(2 * time.Minute), Outcome: webhook.FinalizeSuccess,
	}); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("expired lease FinalizeDelivery = %v, want ErrLeaseLost", err)
	}
	// RenewDeliveryLease validation, success, and stale/expired failure (R-07).
	if err := st.RenewDeliveryLease(ctx, "", "tok", now, now.Add(time.Minute)); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatalf("empty RenewDeliveryLease = %v, want ErrInvalid", err)
	}
	if err := st.RenewDeliveryLease(ctx, claimed[0].ID, "wrong-token", now.Add(2*time.Second), now.Add(2*time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("stale RenewDeliveryLease = %v, want ErrLeaseLost", err)
	}
	if err := st.RenewDeliveryLease(ctx, claimed[0].ID, claimed[0].LeaseToken, now.Add(2*time.Minute), now.Add(3*time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("expired RenewDeliveryLease = %v, want ErrLeaseLost", err)
	}
	if err := st.RenewDeliveryLease(ctx, claimed[0].ID, claimed[0].LeaseToken, now.Add(2*time.Second), now.Add(2*time.Minute)); err != nil {
		t.Fatalf("valid RenewDeliveryLease = %v", err)
	}
	// Matching unexpired lease finalizes delivery AND resets consecutive_failures atomically!
	del = claimed[0]
	del.Status = webhook.DeliverySucceeded
	del.CompletedAt = &now
	if res, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: del, Now: now.Add(3 * time.Second), Outcome: webhook.FinalizeSuccess,
	}); err != nil || res.FinalStatus != webhook.DeliverySucceeded {
		t.Fatalf("FinalizeDelivery success = (%+v, %v)", res, err)
	}
	gotSub, _, _ := st.GetSubscription(ctx, "t1", "tenant", "t1", "s1")
	if gotSub.ConsecutiveFailures != 0 {
		t.Fatalf("FinalizeDelivery success did not reset consecutive_failures: %+v", gotSub)
	}
	// ClaimDueDeliveries with limit <= 0 defaults cleanly.
	if _, err := st.ClaimDueDeliveries(ctx, now, now.Add(time.Minute), 0); err != nil {
		t.Fatal(err)
	}
	// EnqueueDelivery with non-nil CompletedAt exercises completed_at branch.
	delComp := del
	delComp.ID = "d-comp"
	delComp.CompletedAt = &now
	if err := st.EnqueueDelivery(ctx, delComp); err != nil {
		t.Fatal(err)
	}
	// Exercise Postgres FOR UPDATE SKIP LOCKED branch in ClaimDueDeliveries.
	pgSt, _ := whdb.NewStore(res.Pool(), dbport.Dialect{Engine: dbport.EnginePostgres})
	_, _ = pgSt.ClaimDueDeliveries(ctx, now, now.Add(time.Minute), 5)
	list, err := st.ListSubscriptionDeliveries(ctx, "t1", "tenant", "t1", "s1", 10)
	if err != nil || len(list) != 3 || list[0].Status != webhook.DeliverySucceeded {
		t.Fatalf("ListSubDeliveries: %+v %v", list, err)
	}
	if pruned, err := st.PruneDeliveries(ctx, now.Add(time.Minute)); err != nil || pruned != 3 {
		t.Fatalf("Prune: %d %v", pruned, err)
	}
	// Enqueue another delivery and verify DeleteSubscription atomically deletes deliveries + subscription!
	del2 := del
	del2.ID = "d2"
	del2.Status = webhook.DeliveryPending
	del2.CompletedAt = nil
	_ = st.EnqueueDelivery(ctx, del2)
	if err := st.DeleteSubscription(ctx, "t1", "tenant", "t1", "s1"); err != nil {
		t.Fatal(err)
	}
	if left, err := st.ListSubscriptionDeliveries(ctx, "t1", "tenant", "t1", "s1", 10); err != nil || len(left) != 0 {
		t.Fatalf("DeleteSubscription left orphan deliveries: %+v %v", left, err)
	}

	// Exercise UOW transaction routing & closed-UOW fail-closed behavior!
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	sr, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	scopedCtx, _ := sr.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	var closedCtx context.Context
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		closedCtx = txCtx
		subUOW := sub
		subUOW.ID = "s-uow"
		if err := st.CreateSubscription(txCtx, subUOW); err != nil {
			return err
		}
		if _, ok, err := st.GetSubscription(txCtx, "t1", "tenant", "t1", "s-uow"); err != nil || !ok {
			return errors.New("uow get failed")
		}
		if _, err := st.ClaimDueDeliveries(txCtx, now, now.Add(time.Minute), 5); err != nil {
			return err
		}
		return st.DeleteSubscription(txCtx, "t1", "tenant", "t1", "s-uow")
	}); err != nil {
		t.Fatalf("UOW webhook ops failed: %v", err)
	}
	if err := st.CreateSubscription(closedCtx, sub); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW CreateSubscription: %v", err)
	}
	if _, _, err := st.GetSubscription(closedCtx, "t1", "tenant", "t1", "s1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW GetSubscription: %v", err)
	}
	if _, err := st.ListSubscriptions(closedCtx, "t1", "tenant", "t1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ListSubscriptions: %v", err)
	}
	if err := st.DeleteSubscription(closedCtx, "t1", "tenant", "t1", "s1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW DeleteSubscription: %v", err)
	}
	if _, err := st.ClaimDueDeliveries(closedCtx, now, now.Add(time.Minute), 5); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ClaimDueDeliveries: %v", err)
	}
	if err := st.UpdateSubscription(closedCtx, sub); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW UpdateSubscription: %v", err)
	}
	if err := st.EnqueueDelivery(closedCtx, del); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW EnqueueDelivery: %v", err)
	}
	if _, err := st.ListDueDeliveries(closedCtx, now, 5); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ListDueDeliveries: %v", err)
	}
	if _, err := st.ListSubscriptionDeliveries(closedCtx, "t1", "tenant", "t1", "s1", 5); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ListSubscriptionDeliveries: %v", err)
	}
	if _, err := st.FinalizeDelivery(closedCtx, webhook.FinalizeDeliveryParams{
		Delivery: del, Now: now, Outcome: webhook.FinalizeSuccess,
	}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW FinalizeDelivery: %v", err)
	}
	if _, err := st.PruneDeliveries(closedCtx, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW PruneDeliveries: %v", err)
	}

	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(whdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
	if _, ok, err := st.GetSubscription(ctx, "t1", "tenant", "t1", "missing"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if list, err := st.ListSubscriptionDeliveries(ctx, "t1", "tenant", "t1", "s1", 0); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	// Closed DB errors.
	_ = res.Pool().Close()
	if _, _, err := st.GetSubscription(ctx, "t1", "tenant", "t1", "s1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListSubscriptions(ctx, "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.FindActiveSubscriptions(ctx, "t1", "tenant", "t1", "a.b"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListDueDeliveries(ctx, now, 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ClaimDueDeliveries(ctx, now, now.Add(time.Minute), 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListSubscriptionDeliveries(ctx, "t1", "tenant", "t1", "s1", 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.PruneDeliveries(ctx, now); err == nil {
		t.Fatal("expected error")
	}
	if err := st.DeleteSubscription(ctx, "t1", "tenant", "t1", "s1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: del, Now: now, Outcome: webhook.FinalizeFailure, CircuitBreakerThreshold: 5,
	}); err == nil {
		t.Fatal("expected error")
	}
}

func TestSQLiteConcurrentClaimDueDeliveries(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh-conc.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"wh": whdb.MigrationsFor(d.Engine),
	}), 4700006, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := whdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	sub := webhook.Subscription{
		ID: "s-conc", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		TargetURL: "https://example.com/hook", Events: []string{"a.b"},
		PrimarySecret: "whsec_1", Active: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	const total = 12
	for i := range total {
		del := webhook.Delivery{
			ID: fmt.Sprintf("d-%d", i), SubscriptionID: "s-conc", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EventName: "a.b", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
			NextAttemptAt: now, CreatedAt: now,
		}
		if err := st.EnqueueDelivery(ctx, del); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]int{}
	errs := make([]error, 0)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			claimed, claimErr := st.ClaimDueDeliveries(ctx, now.Add(time.Second), now.Add(time.Minute), 4)
			mu.Lock()
			defer mu.Unlock()
			if claimErr != nil {
				errs = append(errs, claimErr)
				return
			}
			for _, c := range claimed {
				seen[c.ID]++
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(errs) > 0 || len(seen) != total {
		t.Fatalf("concurrent claim errs=%v claimed=%d want %d", errs, len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("delivery %s claimed %d times", id, n)
		}
	}
	// Exercise FinalizeDelivery & RenewDeliveryLease edge cases.
	res2, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh-cond.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Pool().Close()
	d2 := res2.Dialect()
	r2, _ := migration.New(res2.Pool(), d2, migration.JoinFS(map[string]fs.FS{"wh": whdb.MigrationsFor(d2.Engine)}), 4700001, 5000000)
	if err := r2.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st2, _ := whdb.NewStore(res2.Pool(), d2)
	_ = st2.CreateSubscription(ctx, sub)
	dCond := webhook.Delivery{
		ID: "d-cond", SubscriptionID: "s-conc", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		EventName: "a.b", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
		Attempts: 1, NextAttemptAt: now, CreatedAt: now,
	}
	if err := st2.EnqueueDelivery(ctx, dCond); err != nil {
		t.Fatal(err)
	}
	claimedCond, err := st2.ClaimDueDeliveries(ctx, now.Add(time.Second), now.Add(time.Minute), 1)
	if err != nil || len(claimedCond) != 1 {
		t.Fatalf("claim d-cond: %v %v", claimedCond, err)
	}
	// RenewDeliveryLease validation & error cases.
	if err := st2.RenewDeliveryLease(ctx, "", "tok", now, now.Add(time.Minute)); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatalf("RenewDeliveryLease empty id = %v", err)
	}
	if err := st2.RenewDeliveryLease(ctx, "d-cond", claimedCond[0].LeaseToken, now.Add(time.Minute), now); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatalf("RenewDeliveryLease leaseUntil<=now = %v, want ErrInvalid", err)
	}
	if err := st2.RenewDeliveryLease(ctx, "missing", "tok", now, now.Add(time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("RenewDeliveryLease missing = %v, want ErrLeaseLost", err)
	}
	if err := st2.RenewDeliveryLease(ctx, "d-cond", "wrong-tok", now, now.Add(time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("RenewDeliveryLease wrong token = %v, want ErrLeaseLost", err)
	}
	if err := st2.RenewDeliveryLease(ctx, "d-cond", claimedCond[0].LeaseToken, now.Add(2*time.Minute), now.Add(3*time.Minute)); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("RenewDeliveryLease expired = %v, want ErrLeaseLost", err)
	}
	if err := st2.RenewDeliveryLease(ctx, "d-cond", claimedCond[0].LeaseToken, now.Add(10*time.Second), now.Add(2*time.Minute)); err != nil {
		t.Fatalf("RenewDeliveryLease valid = %v", err)
	}
	// Atomic failure opening circuit breaker transitions delivery to DeliveryDead in ONE transaction!
	rel := claimedCond[0]
	rel.Attempts = 1
	rel.Status = webhook.DeliveryPending
	fres, err := st2.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: rel, Now: now.Add(15 * time.Second), Outcome: webhook.FinalizeFailure, CircuitBreakerThreshold: 1,
	})
	if err != nil || !fres.CircuitOpened || fres.SubActive || fres.FinalStatus != webhook.DeliveryDead {
		t.Fatalf("atomic breaker FinalizeDelivery = (%+v, %v)", fres, err)
	}
	// Already finalized -> ErrLeaseLost on replay!
	if _, err := st2.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: rel, Now: now.Add(16 * time.Second), Outcome: webhook.FinalizeFailure, CircuitBreakerThreshold: 1,
	}); !errors.Is(err, webhook.ErrLeaseLost) {
		t.Fatalf("replay FinalizeDelivery = %v, want ErrLeaseLost", err)
	}

	// Exercise SQLite withWriteTx rollback path when inner query fails on dropped table.
	if _, err := res.Pool().ExecContext(ctx, "DROP TABLE pangolin_webhook_deliveries"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimDueDeliveries(ctx, now, now.Add(time.Minute), 5); err == nil {
		t.Fatal("expected error after table drop")
	}
	if _, err := st.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{
		Delivery: rel, Now: now, Outcome: webhook.FinalizeSuccess,
	}); err == nil {
		t.Fatal("expected FinalizeDelivery error after table drop")
	}
	if err := st.RenewDeliveryLease(ctx, "d-cond", "tok", now, now.Add(time.Minute)); err == nil {
		t.Fatal("expected RenewDeliveryLease error after table drop")
	}
}
