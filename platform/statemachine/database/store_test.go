package database_test

import (
	"context"
	"errors"
	"github.com/pangolin-framework/pangolin/domain"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type ticketValue struct {
	domain.ValueObject
	id, state string
}

func (x ticketValue) Validate() error {
	if x.id == "" || x.state == "" {
		return domain.Invalid
	}
	return nil
}

type ticket struct {
	private []byte
	ID      string
	Tenant  string
	State   string
}

func (t *ticket) GetID() string       { return t.ID }
func (t *ticket) GetTenantID() string { return t.Tenant }

type localAwareResource struct {
	inner dbport.Resource
	bus   *local.Bus
}

type localTx struct {
	inner uow.Transaction
	queue *local.Queue
}

func (t localTx) BeforeCommit(ctx context.Context) error {
	if t.queue != nil {
		return t.queue.Drain(ctx, nil)
	}
	return nil
}
func (t localTx) Commit(ctx context.Context) error   { return t.inner.Commit(ctx) }
func (t localTx) Rollback(ctx context.Context) error { return t.inner.Rollback(ctx) }

func (r localAwareResource) DatabaseKey() string       { return r.inner.DatabaseKey() }
func (r localAwareResource) RequiresTransaction() bool { return r.inner.RequiresTransaction() }
func (r localAwareResource) Begin(ctx context.Context, opts uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	ctx, tx, err := r.inner.Begin(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	if r.bus != nil {
		var q *local.Queue
		ctx, q = r.bus.Attach(ctx)
		return ctx, localTx{inner: tx, queue: q}, nil
	}
	return ctx, tx, nil
}

func scopedCtx(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestHistoryStoreAndRecorderSQLite(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(smdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sm.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"sm": smdb.MigrationsFor(d.Engine)}), 4800001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "sm", Directory: "sm"}}); err != nil {
		t.Fatal(err)
	}

	store := smdb.NewHistoryStore(d)
	rec := smdb.NewHistoryRecorder[*ticket, string, string](store)
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, smdb.NewHistoryRecorder[ticketValue, string, string](store).LocalHandler(10))
	if err != nil {
		t.Fatal(err)
	}

	mgr, err := uow.NewManager(localAwareResource{inner: res, bus: bus}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	def, err := statemachine.NewBuilder[*ticket, string, string]("ticket", func(tk *ticket) string { return tk.State }, func(tk *ticket, s string) { tk.State = s }).
		Initial("open").
		State("open").
		Permit("assign", "in_progress").
		Ignore("ping").
		State("in_progress").
		Permit("resolve", "resolved").
		State("resolved").
		Build()
	if err != nil {
		t.Fatal(err)
	}

	// Test both OnTransition hook and LocalHandler paths, plus atomic rollback.
	runnerLocal, _ := statemachine.NewRunner(def,
		statemachine.WithEntityType[*ticket, string, string]("ticket"),
		statemachine.WithLocalBus[*ticket, string, string](bus),
		statemachine.WithEventProjection(func(tr statemachine.Transition[*ticket, string, string]) (ticketValue, error) {
			return ticketValue{id: tr.Entity.ID, state: tr.Entity.State}, nil
		}),
	)
	runnerHook, _ := statemachine.NewRunner(def,
		statemachine.WithEntityType[*ticket, string, string]("ticket"),
		statemachine.WithOnTransition[*ticket, string, string](rec.OnTransition),
	)

	ctxT1 := scopedCtx(t, "t1", "u1")
	ctxT2 := scopedCtx(t, "t2", "u2")
	tk := &ticket{ID: "tk-1", Tenant: "t1", State: "open"}

	// Commit via LocalHandler.
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := runnerLocal.Fire(uctx, tk, "assign", statemachine.WithReason("picked up"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Rolled-back UOW must NOT persist history.
	rollbackErr := errors.New("abort")
	_ = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runnerHook.Fire(uctx, tk, "resolve", statemachine.WithReason("rolled back")); err != nil {
			return err
		}
		return rollbackErr
	})

	// Commit via OnTransition hook.
	tk.State = "in_progress"
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := runnerHook.Fire(uctx, tk, "resolve", statemachine.WithReason("fixed"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Verify pagination, filtering, and tenant isolation.
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		page, err := store.List(uctx, smdb.HistoryFilter{
			MachineName: "ticket",
			EntityType:  "ticket",
			EntityID:    "tk-1",
			Limit:       1,
			Offset:      0,
		})
		if err != nil {
			return err
		}
		if page.Total != 2 || len(page.Items) != 1 || page.Items[0].ToState != "resolved" {
			t.Fatalf("unexpected page 1: %+v", page)
		}
		page2, err := store.List(uctx, smdb.HistoryFilter{EntityID: "tk-1", Limit: 1000, Offset: -1})
		if err != nil {
			return err
		}
		if page2.Total != 2 || len(page2.Items) != 2 {
			t.Fatalf("unexpected page 2: %+v", page2)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := mgr.Within(ctxT2, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		page, err := store.List(uctx, smdb.HistoryFilter{})
		if err != nil {
			return err
		}
		if page.Total != 0 || len(page.Items) != 0 {
			t.Fatalf("tenant 2 saw tenant 1 history: %+v", page)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Error paths: nil store/ctx, missing fields, non-changed transition.
	if _, err := store.Record(nil, smdb.HistoryEntry{}); !errors.Is(err, smdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.List(nil, smdb.HistoryFilter{}); !errors.Is(err, smdb.ErrInvalid) {
		t.Fatal(err)
	}
	if err := rec.OnTransition(ctxT1, statemachine.Transition[*ticket, string, string]{Changed: false}); err != nil {
		t.Fatal(err)
	}
	var nilRec *smdb.HistoryRecorder[*ticket, string, string]
	if err := nilRec.OnTransition(ctxT1, statemachine.Transition[*ticket, string, string]{Changed: true}); !errors.Is(err, smdb.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := store.Record(uctx, smdb.HistoryEntry{}); !errors.Is(err, smdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for missing fields, got %v", err)
		}
		// Explicit Record with defaults for ActorKind/ActorID/At using deterministic HistoryStore.Clock.
		store.Clock = clock.NewSentinelFake()
		saved, err := store.Record(uctx, smdb.HistoryEntry{
			MachineName: "ticket",
			EntityType:  "ticket",
			EntityID:    "tk-2",
			FromState:   "open",
			ToState:     "closed",
			Trigger:     "close",
		})
		if err != nil || saved.ActorID != "u1" || !saved.At.Equal(clock.SentinelTime) {
			t.Fatalf("default record with sentinel clock: %+v %v", saved, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Outside UOW and unscoped error paths.
	if _, err := store.Record(ctxT1, smdb.HistoryEntry{}); err == nil {
		t.Fatal("expected error outside UOW")
	}
	if _, err := store.List(context.Background(), smdb.HistoryFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied, got %v", err)
	}
	if _, err := store.List(ctxT1, smdb.HistoryFilter{}); err == nil {
		t.Fatal("expected error listing outside UOW")
	}
	// LocalHandler with wrong event type.
	lh := rec.LocalHandler(1)
	if err := lh.Handle(ctxT1, "wrong-type"); !errors.Is(err, smdb.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on wrong event type, got %v", err)
	}
}
