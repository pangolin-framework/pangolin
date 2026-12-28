package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	decStore "github.com/pangolin-framework/pangolin/modules/decisions/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestDecisionLogSQLiteRollbackPreservesLogWithoutDeadlock(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "decisions.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()

	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"decisions": decStore.MigrationsFor(dbport.EngineSQLite),
	}), 4970001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "decisions", Directory: "decisions"}}); err != nil {
		t.Fatal(err)
	}
	store, err := decStore.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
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
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	svc, err := decisions.NewService(decisions.Config{
		Clock:      clk,
		LogStore:   store,
		UOWManager: mgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	spec, err := decisions.Define[struct {
		Amount int    `json:"amount"`
		Secret string `json:"secret"`
	}, bool]("risk.approve")
	if err != nil {
		t.Fatal(err)
	}
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Amount int    `json:"amount"`
		Secret string `json:"secret"`
	}) (bool, *float64, error) {
		return in.Amount < 100, nil, nil
	})
	if err := decisions.RegisterSpec(svc, spec); err != nil {
		t.Fatal(err)
	}

	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate MaxOpen(1) SQLite single-writer outer RW UOW evaluating a decision
	// and then rolling back because the decision rejected the transaction.
	var decID string
	boom := errors.New("rejected by risk rule")
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		r := decisions.Evaluate(txCtx, svc, spec, struct {
			Amount int    `json:"amount"`
			Secret string `json:"secret"`
		}{Amount: 500, Secret: "top-secret"})
		decID = r.DecisionID
		if !r.IsDetermined() || r.Value {
			t.Fatalf("unexpected decision result: %+v", r)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("outer UOW err = %v, want %v", err, boom)
	}

	// DecisionLog MUST be persisted even though the outer transaction rolled back!
	rec, ok, err := store.GetLog(aCtx, decID)
	if err != nil || !ok {
		t.Fatalf("decision log missing after outer rollback (MaxOpen=1): ok=%v err=%v", ok, err)
	}
	if rec.DecisionName != "risk.approve" || !rec.Determined {
		t.Fatalf("unexpected log record: %+v", rec)
	}
	if string(rec.InputRedacted) == "" || string(rec.InputRedacted) == `{"amount":500,"secret":"top-secret"}` {
		t.Fatalf("expected redacted input, got %s", rec.InputRedacted)
	}

	// Verify ListLogs, filtering, and MigrationsFor across all 3 engines.
	det := true
	logs, err := store.ListLogs(aCtx, decStoreFilter("risk.approve", &det))
	if err != nil || len(logs) != 1 || logs[0].DecisionID != decID {
		t.Fatalf("ListLogs = (%+v, %v)", logs, err)
	}
	if err := store.InsertLog(aCtx, rec); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("InsertLog outside UOW = %v, want ErrRequired", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(decStore.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
	if _, err := decStore.NewStore(nil, res.Dialect()); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("NewStore(nil) = %v, want ErrInvalid", err)
	}
}

func decStoreFilter(name string, det *bool) decisions.LogFilter {
	return decisions.LogFilter{DecisionName: name, DeterminedOnly: det, Limit: 10}
}
