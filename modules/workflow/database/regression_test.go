package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testScopeProvider struct {
	kinds []string
}

func (p testScopeProvider) Kinds() []string { return p.kinds }
func (p testScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "rev-1"}, nil
}
func (p testScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func orgScopedCtx(t *testing.T, tenantID, kind, scopeID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
		},
		testScopeProvider{kinds: []string{"tenant", "org.enterprise", "org.organization"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: scopeID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestWorkflowStoreOwnerIsolationClosedUOWAndMigrationBackfill(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "wf_reg.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	// 1. Test additive migration backfill: apply 4800005 first, insert legacy rows, then apply 4800011!
	fullFS := wfdb.MigrationsFor(d.Engine)
	raw4800005, err := fs.ReadFile(fullFS, "4800005_workflow.sql")
	if err != nil {
		t.Fatal(err)
	}
	v1Only := fstest.MapFS{"4800005_workflow.sql": &fstest.MapFile{Data: raw4800005}}
	mig1, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wf": v1Only}), 4800005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig1.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wf", Directory: "wf"}}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	ts := dbport.TimestampParam(d, now)
	if _, err := res.Pool().Exec(
		"INSERT INTO pangolin_workflow_instances (id, tenant_id, scope_kind, scope_id, workflow_name, status, current_step, state_json, state_format, version, wait_event_name, wait_event_key, next_wake_at, retry_count, created_at, updated_at, completed_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		"legacy-1", "t1", "org.organization", "org-legacy", "wf", "waiting", "w", `{}`, workflow.StateFormatV1, 1, "ev", "k", nil, 0, ts, ts, nil,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().Exec(
		"INSERT INTO pangolin_workflow_subscriptions (id, tenant_id, instance_id, event_name, event_key, created_at) VALUES (?,?,?,?,?,?)",
		"sub-legacy", "t1", "legacy-1", "ev", "k", ts,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().Exec(
		"INSERT INTO pangolin_workflow_errors (id, tenant_id, instance_id, step_name, message, attempt, occurred_at) VALUES (?,?,?,?,?,?,?)",
		"err-legacy", "t1", "legacy-1", "s1", "boom", 1, ts,
	); err != nil {
		t.Fatal(err)
	}

	// Now apply 4800011_workflow_v051.sql!
	mig2, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wf": fullFS}), 4800011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig2.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wf", Directory: "wf"}}); err != nil {
		t.Fatal(err)
	}
	if err := mig2.CheckCompatibility(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Verify legacy subscription and error were backfilled to (org.organization, org-legacy)!
	st, err := wfdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	ctxLegacy := orgScopedCtx(t, "t1", "org.organization", "org-legacy")
	ctxOther := orgScopedCtx(t, "t1", "org.organization", "org-other")
	ctxT2 := scopedCtx(t, "t2")

	subsLegacy, err := st.FindSubscriptions(ctxLegacy, "t1", "ev", "k")
	if err != nil || len(subsLegacy) != 1 || subsLegacy[0].ID != "sub-legacy" {
		t.Fatalf("expected backfilled subscription for org-legacy, got %+v %v", subsLegacy, err)
	}
	subsOther, err := st.FindSubscriptions(ctxOther, "t1", "ev", "k")
	if err != nil || len(subsOther) != 0 {
		t.Fatalf("org-other must not see org-legacy subscription: %+v %v", subsOther, err)
	}
	errsLegacy, err := st.ListErrors(ctxLegacy, "t1", "legacy-1")
	if err != nil || len(errsLegacy) != 1 || errsLegacy[0].ID != "err-legacy" {
		t.Fatalf("expected backfilled error for org-legacy, got %+v %v", errsLegacy, err)
	}
	errsOther, err := st.ListErrors(ctxOther, "t1", "legacy-1")
	if err != nil || len(errsOther) != 0 {
		t.Fatalf("org-other must not see org-legacy error: %+v %v", errsOther, err)
	}

	// 2. Owner isolation on InsertInstance, UpdateInstance, ListInstances, InsertEvent, ConsumeUnconsumedEvent, UpsertSubscription, DeleteSubscriptionsForInstance, InsertError!
	instOther := workflow.Instance{
		ID: "inst-other", TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-other",
		WorkflowName: "wf", Status: workflow.StatusRunning, CurrentStep: "s1",
		StateJSON: `{}`, StateFormat: workflow.StateFormatV1, Version: 1,
		NextWakeAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	// Inserting org-other's instance using org-legacy context must fail with ErrDenied!
	if err := st.InsertInstance(ctxLegacy, instOther); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied on mismatched InsertInstance, got %v", err)
	}
	if err := st.InsertInstance(ctxOther, instOther); err != nil {
		t.Fatal(err)
	}
	// Updating org-other's instance using org-legacy context must fail with ErrDenied!
	instOther.Version = 2
	if err := st.UpdateInstance(ctxLegacy, instOther, 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied on mismatched UpdateInstance, got %v", err)
	}
	// ListInstances filters strictly by active scope!
	listOther, err := st.ListInstances(ctxOther, "t1", workflow.ListFilter{Limit: 999})
	if err != nil || len(listOther) != 1 || listOther[0].ID != "inst-other" {
		t.Fatalf("ListInstances leaked across scope: %+v %v", listOther, err)
	}
	// Cross-tenant context rejected across all store methods!
	if _, _, err := st.GetInstance(ctxT2, "t1", "inst-other"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("GetInstance cross-tenant: %v", err)
	}
	if _, err := st.ListInstances(ctxT2, "t1", workflow.ListFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListInstances cross-tenant: %v", err)
	}
	if err := st.InsertEvent(ctxT2, workflow.EventRecord{ID: "e-bad", TenantID: "t1", EventName: "e", EventKey: "k", PayloadJSON: `{}`, PublishedAt: now}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("InsertEvent cross-tenant: %v", err)
	}
	if _, _, err := st.ConsumeUnconsumedEvent(ctxT2, "t1", "e", "k", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ConsumeUnconsumedEvent cross-tenant: %v", err)
	}
	if err := st.UpsertSubscription(ctxT2, workflow.Subscription{ID: "s-bad", TenantID: "t1", InstanceID: "i", EventName: "e", EventKey: "k", CreatedAt: now}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UpsertSubscription cross-tenant: %v", err)
	}
	if _, err := st.FindSubscriptions(ctxT2, "t1", "e", "k"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("FindSubscriptions cross-tenant: %v", err)
	}
	if err := st.DeleteSubscriptionsForInstance(ctxT2, "t1", "i"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("DeleteSubscriptionsForInstance cross-tenant: %v", err)
	}
	if err := st.InsertError(ctxT2, workflow.ErrorRecord{ID: "er-bad", TenantID: "t1", InstanceID: "i", StepName: "s", Message: "m", Attempt: 1, OccurredAt: now}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("InsertError cross-tenant: %v", err)
	}
	if _, err := st.ListErrors(ctxT2, "t1", "i"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListErrors cross-tenant: %v", err)
	}

	// 3. Events isolated by (tenant_id, scope_kind, scope_id) + concurrent ConsumeUnconsumedEvent!
	for i := range 2 {
		ev := workflow.EventRecord{
			ID: "ev-a-" + string(rune('1'+i)), TenantID: "t1",
			EventName: "burst", EventKey: "k1", PayloadJSON: `{"ok":true}`,
			PublishedAt: now.Add(time.Duration(i) * time.Millisecond),
		}
		if err := st.InsertEvent(ctxLegacy, ev); err != nil {
			t.Fatal(err)
		}
	}
	// org-other cannot consume org-legacy's events!
	if _, found, err := st.ConsumeUnconsumedEvent(ctxOther, "t1", "burst", "k1", now); err != nil || found {
		t.Fatalf("org-other consumed org-legacy event! found=%v err=%v", found, err)
	}
	// Two concurrent org-legacy waiters consume both distinct events!
	var wg sync.WaitGroup
	var consumedCount atomic.Int32
	var idsMu sync.Mutex
	consumedIDs := map[string]bool{}
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			ev, found, err := st.ConsumeUnconsumedEvent(ctxLegacy, "t1", "burst", "k1", now)
			if err != nil {
				t.Errorf("concurrent consume err: %v", err)
				return
			}
			if found {
				consumedCount.Add(1)
				idsMu.Lock()
				consumedIDs[ev.ID] = true
				idsMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if consumedCount.Load() != 2 || len(consumedIDs) != 2 {
		t.Fatalf("expected 2 distinct events consumed concurrently, count=%d ids=%v", consumedCount.Load(), consumedIDs)
	}

	// 4. Closed UOW context MUST fail closed in runner(ctx) (NEVER fall back to s.DB)!
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	var closedCtx context.Context
	if err := mgr.Within(ctxOther, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		closedCtx = uctx
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetInstance(closedCtx, "t1", "inst-other"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW GetInstance, got %v", err)
	}
	if err := st.InsertInstance(closedCtx, instOther); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW InsertInstance, got %v", err)
	}
	if err := st.UpdateInstance(closedCtx, instOther, 1); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW UpdateInstance, got %v", err)
	}
	if _, err := st.ListInstances(closedCtx, "t1", workflow.ListFilter{}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW ListInstances, got %v", err)
	}
	if _, err := st.ListDueInstances(closedCtx, now, 0); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW ListDueInstances, got %v", err)
	}
	if err := st.InsertEvent(closedCtx, workflow.EventRecord{ID: "x", TenantID: "t1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW InsertEvent, got %v", err)
	}
	if _, _, err := st.ConsumeUnconsumedEvent(closedCtx, "t1", "e", "k", now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW ConsumeUnconsumedEvent, got %v", err)
	}
	if err := st.UpsertSubscription(closedCtx, workflow.Subscription{ID: "x", TenantID: "t1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW UpsertSubscription, got %v", err)
	}
	if _, err := st.FindSubscriptions(closedCtx, "t1", "e", "k"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW FindSubscriptions, got %v", err)
	}
	if err := st.DeleteSubscriptionsForInstance(closedCtx, "t1", "i"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW DeleteSubscriptionsForInstance, got %v", err)
	}
	if err := st.InsertError(closedCtx, workflow.ErrorRecord{ID: "x", TenantID: "t1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW InsertError, got %v", err)
	}
	if _, err := st.ListErrors(closedCtx, "t1", "i"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on closed UOW ListErrors, got %v", err)
	}

	// 5. Unscoped DeleteSubscriptionsForInstance and ListErrors still work for worker/admin contexts!
	if errs, err := st.ListErrors(context.Background(), "t1", "legacy-1"); err != nil || len(errs) != 1 {
		t.Fatalf("unscoped ListErrors: %+v %v", errs, err)
	}
	if err := st.DeleteSubscriptionsForInstance(context.Background(), "t1", "legacy-1"); err != nil {
		t.Fatalf("unscoped DeleteSubscriptionsForInstance: %v", err)
	}
	// Unparseable timestamp surfaces error cleanly.
	if _, err := res.Pool().Exec("UPDATE pangolin_workflow_instances SET created_at = 'not-a-timestamp' WHERE id = 'inst-other'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetInstance(ctxOther, "t1", "inst-other"); err == nil {
		t.Fatal("expected ParseTimestamp error on corrupt created_at")
	}
	// Verify Postgres/MySQL dialect lockClause branch works cleanly (non-empty FOR UPDATE SKIP LOCKED).
	pgStore, err := wfdb.NewStore(res.Pool(), dbport.PostgresDialect)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pgStore.ConsumeUnconsumedEvent(ctxOther, "t1", "e", "k", now); err == nil {
		t.Fatal("expected sqlite syntax error from postgres FOR UPDATE SKIP LOCKED SQL")
	}
}
