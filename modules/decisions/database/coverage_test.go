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
	decdb "github.com/pangolin-framework/pangolin/modules/decisions/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestDecisionsDBStoreErrorAndFilterPaths(t *testing.T) {
	ctx := context.Background()
	if _, err := decdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("nil DB err = %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "dc.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"decisions": decdb.MigrationsFor(dbport.EngineSQLite),
	}), 4970001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "decisions", Directory: "decisions"}}); err != nil {
		t.Fatal(err)
	}
	st, err := decdb.NewStore(res.Pool(), res.Dialect())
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
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()

	// Unscoped & invalid rejected.
	if err := st.InsertLog(aCtx, decisions.DecisionLogRecord{}); !errors.Is(err, decisions.ErrInvalid) {
		t.Fatalf("empty rec err = %v", err)
	}
	if err := st.InsertLog(ctx, decisions.DecisionLogRecord{DecisionID: "d1", DecisionName: "x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped InsertLog err = %v", err)
	}
	if _, _, err := st.GetLog(ctx, "d1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped GetLog err = %v", err)
	}
	if _, err := st.ListLogs(ctx, decisions.LogFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped ListLogs err = %v", err)
	}
	conf := 0.9
	rec := decisions.DecisionLogRecord{
		DecisionID: "d1", DecisionName: "x.y", Provider: "cel", Determined: true,
		Confidence: &conf, InputRedacted: json.RawMessage(`{"a":1}`), OutputRedacted: json.RawMessage(`true`), CreatedAt: now,
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertLog(txCtx, rec)
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate returns ErrConflict.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertLog(txCtx, rec)
	}); !errors.Is(err, decisions.ErrConflict) {
		t.Fatalf("dup InsertLog err = %v", err)
	}
	// Read inside ReadOnly UOW + outside UOW + ListLogs with filters.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		got, ok, err := st.GetLog(txCtx, "d1")
		if err != nil || !ok || got.Confidence == nil || *got.Confidence != conf {
			return errors.New("bad GetLog in UOW")
		}
		det := true
		rows, err := st.ListLogs(txCtx, decisions.LogFilter{DecisionName: "x.y", DeterminedOnly: &det, Limit: 999, Offset: -1})
		if err != nil || len(rows) != 1 {
			return errors.New("bad ListLogs in UOW")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.GetLog(aCtx, "missing"); err != nil || ok {
		t.Fatalf("missing GetLog = (%v, %v)", ok, err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(decdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	// Closed-DB error paths cover stdRows/query error branches.
	_ = res.Pool().Close()
	if _, _, err := st.GetLog(aCtx, "d1"); err == nil {
		t.Fatal("expected error on closed DB GetLog")
	}
	if _, err := st.ListLogs(aCtx, decisions.LogFilter{Limit: 10}); err == nil {
		t.Fatal("expected error on closed DB ListLogs")
	}
}
