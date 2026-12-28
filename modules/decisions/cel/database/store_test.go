package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
	celdb "github.com/pangolin-framework/pangolin/modules/decisions/cel/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCELDBStoreRoundTripAndMigrations(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cel.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"cel": celdb.MigrationsFor(dbport.EngineSQLite),
	}), 4970002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "cel", Directory: "cel"}}); err != nil {
		t.Fatal(err)
	}
	st, err := celdb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	uowMgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	mgr, err := cel.NewManager(st, clk, cel.DefaultCostLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "integer"}}}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		v1, err := mgr.SaveDraft(txCtx, "t-1", "test.rule", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "x > 5"}, "alice")
		if err != nil || v1.Version != 1 {
			return err
		}
		if err := mgr.UpsertTestCase(txCtx, cel.TestCase{
			TenantID: "t-1", DecisionName: "test.rule", CaseID: "c1", Name: "gt5",
			InputJSON: json.RawMessage(`{"x": 10}`), ExpectedOutputJSON: json.RawMessage(`true`),
		}); err != nil {
			return err
		}
		_, err = mgr.Publish(txCtx, "t-1", "test.rule", 1, schema)
		return err
	}); err != nil {
		t.Fatalf("publish workflow: %v", err)
	}
	pub, ok, err := st.GetPublishedVersion(aCtx, "t-1", "test.rule")
	if err != nil || !ok || pub.Version != 1 {
		t.Fatalf("GetPublishedVersion = (%+v, %v, %v)", pub, ok, err)
	}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return mgr.DeleteTestCase(txCtx, "t-1", "test.rule", "c1")
	}); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(celdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}

	// Cross-tenant writes and reads MUST fail closed; HostTenantID reads allowed.
	hostIDFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, decisions.HostTenantID, true
	}
	hostReg, _ := scope.NewRegistry(hostIDFn, scope.TenantScopeProvider{Identity: hostIDFn})
	hostCtx, _ := hostReg.Bind(ctx, scope.ScopeRef{TenantID: decisions.HostTenantID, Kind: "tenant", ID: decisions.HostTenantID})
	if err := uowMgr.Within(hostCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, err := mgr.SaveDraft(txCtx, decisions.HostTenantID, "global.tpl", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "x > 0"}, "admin")
		return err
	}); err != nil {
		t.Fatalf("host SaveDraft: %v", err)
	}
	if _, _, err := st.GetVersion(aCtx, decisions.HostTenantID, "global.tpl", 1); err != nil {
		t.Fatalf("tenant reading host template denied: %v", err)
	}
	if _, _, err := st.GetVersion(aCtx, "t-other", "test.rule", 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant GetVersion err = %v, want scope.ErrDenied", err)
	}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertVersion(txCtx, cel.RulesetVersion{TenantID: "t-other", DecisionName: "x", Version: 1, CreatedAt: clk.Now()})
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant InsertVersion err = %v, want scope.ErrDenied", err)
	}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.SetPublished(txCtx, "t-other", "x", 1, clk.Now())
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant SetPublished err = %v, want scope.ErrDenied", err)
	}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertTestCase(txCtx, cel.TestCase{TenantID: "t-other", DecisionName: "x", CaseID: "c1", UpdatedAt: clk.Now()})
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant UpsertTestCase err = %v, want scope.ErrDenied", err)
	}
	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.DeleteTestCase(txCtx, "t-other", "x", "c1")
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant DeleteTestCase err = %v, want scope.ErrDenied", err)
	}
	if _, err := st.ListTestCases(context.Background(), "t-1", "test.rule"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped ListTestCases err = %v, want scope.ErrDenied", err)
	}
	if _, err := st.MaxVersion(aCtx, "t-other", "test.rule"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant MaxVersion err = %v, want scope.ErrDenied", err)
	}
	if _, _, err := st.GetPublishedVersion(aCtx, "t-other", "test.rule"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant GetPublishedVersion err = %v, want scope.ErrDenied", err)
	}
}
