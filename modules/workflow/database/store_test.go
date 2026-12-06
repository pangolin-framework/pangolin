package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestWorkflowStoreSQLiteAndUOW(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(wfdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	if _, err := wfdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wfdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wf": wfdb.MigrationsFor(d.Engine)}), 4800011, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wf", Directory: "wf"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := wfdb.NewStore(res.Pool(), d)
	ctx := scopedCtx(t, "t1")
	now := time.Now().UTC().Truncate(time.Microsecond)

	inst := workflow.Instance{
		ID: "i1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowName: "wf", Status: workflow.StatusRunning, CurrentStep: "s1",
		StateJSON: `{}`, StateFormat: workflow.StateFormatV1, Version: 1,
		NextWakeAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertInstance(ctx, inst); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertInstance(ctx, inst); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if _, ok, err := st.GetInstance(ctx, "t1", "missing"); err != nil || ok {
		t.Fatal("expected missing")
	}
	if got, ok, err := st.GetInstance(ctx, "t1", "i1"); err != nil || !ok || got.ID != "i1" {
		t.Fatalf("get: %+v %v %v", got, ok, err)
	}
	inst.Version = 2
	if err := st.UpdateInstance(ctx, inst, 99); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	if err := st.UpdateInstance(ctx, inst, 1); err != nil {
		t.Fatal(err)
	}
	if list, err := st.ListInstances(ctx, "t1", workflow.ListFilter{WorkflowName: "wf", Status: workflow.StatusRunning}); err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if due, err := st.ListDueInstances(ctx, now.Add(time.Second), 10); err != nil || len(due) != 1 {
		t.Fatalf("due: %+v %v", due, err)
	}

	ev := workflow.EventRecord{ID: "e1", TenantID: "t1", EventName: "ev", EventKey: "k1", PayloadJSON: `{"a":1}`, PublishedAt: now}
	if err := st.InsertEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if gotEv, ok, err := st.ConsumeUnconsumedEvent(ctx, "t1", "ev", "k1", now); err != nil || !ok || gotEv.ID != "e1" {
		t.Fatalf("consume: %+v %v %v", gotEv, ok, err)
	}
	if _, ok, err := st.ConsumeUnconsumedEvent(ctx, "t1", "ev", "k1", now); err != nil || ok {
		t.Fatal("expected already consumed")
	}

	sub := workflow.Subscription{ID: "s1", TenantID: "t1", InstanceID: "i1", EventName: "ev", EventKey: "k1", CreatedAt: now}
	if err := st.UpsertSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if subs, err := st.FindSubscriptions(ctx, "t1", "ev", "k1"); err != nil || len(subs) != 1 {
		t.Fatalf("subs: %+v %v", subs, err)
	}
	if err := st.DeleteSubscriptionsForInstance(ctx, "t1", "i1"); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertError(ctx, workflow.ErrorRecord{ID: "er1", TenantID: "t1", InstanceID: "i1", StepName: "s1", Message: "boom", Attempt: 1, OccurredAt: now}); err != nil {
		t.Fatal(err)
	}
	if errs, err := st.ListErrors(ctx, "t1", "i1"); err != nil || len(errs) != 1 {
		t.Fatalf("errors: %+v %v", errs, err)
	}

	// Exercise UOW executor path.
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := st.ListInstances(uctx, "t1", workflow.ListFilter{}); err != nil {
			return err
		}
		if _, _, err := st.GetInstance(uctx, "t1", "i1"); err != nil {
			return err
		}
		inst.Version = 3
		return st.UpdateInstance(uctx, inst, 2)
	}); err != nil {
		t.Fatal(err)
	}

	// Closed DB exercises SQL error branches.
	_ = res.Pool().Close()
	_, _, _ = st.GetInstance(ctx, "t1", "i1")
	_, _ = st.ListInstances(ctx, "t1", workflow.ListFilter{})
	_, _ = st.ListDueInstances(ctx, now, 10)
	_, _, _ = st.ConsumeUnconsumedEvent(ctx, "t1", "ev", "k1", now)
	_, _ = st.FindSubscriptions(ctx, "t1", "ev", "k1")
	_, _ = st.ListErrors(ctx, "t1", "i1")
}
