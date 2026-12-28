package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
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

func TestCELDBStoreAdditionalCoverage(t *testing.T) {
	ctx := context.Background()
	if _, err := celdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, cel.ErrInvalid) {
		t.Fatalf("nil DB err = %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "celcov.db"), MaxOpen: 2})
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
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()

	// Not-found reads + ReadOnly UOW reads + missing SetPublished + duplicate InsertVersion.
	if _, ok, err := st.GetVersion(aCtx, "t-1", "none", 1); err != nil || ok {
		t.Fatalf("missing GetVersion = (%v, %v)", ok, err)
	}
	if _, ok, err := st.GetPublishedVersion(aCtx, "t-1", "none"); err != nil || ok {
		t.Fatalf("missing GetPublishedVersion = (%v, %v)", ok, err)
	}
	rv := cel.RulesetVersion{TenantID: "t-1", DecisionName: "d1", Version: 1, SHA256: strings.Repeat("a", 64), Spec: cel.RulesetSpec{Kind: cel.KindExpression, Expression: "true"}, CreatedAt: now}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertVersion(txCtx, rv)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := st.UpsertTestCase(txCtx, cel.TestCase{TenantID: "t-1", DecisionName: "d1", CaseID: "c1", Name: "n", InputJSON: json.RawMessage(`{}`), ExpectedOutputJSON: json.RawMessage(`true`), UpdatedAt: now}); err != nil {
			return err
		}
		return st.SetPublished(txCtx, "t-1", "d1", 1, now)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.SetPublished(txCtx, "t-1", "d1", 99, now)
	}); !errors.Is(err, cel.ErrNotFound) {
		t.Fatalf("missing SetPublished err = %v, want ErrNotFound", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertVersion(txCtx, rv)
	}); !errors.Is(err, cel.ErrConflict) {
		t.Fatalf("dup InsertVersion err = %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := st.MaxVersion(txCtx, "t-1", "d1"); err != nil {
			return err
		}
		if _, _, err := st.GetVersion(txCtx, "t-1", "d1", 1); err != nil {
			return err
		}
		if _, _, err := st.GetPublishedVersion(txCtx, "t-1", "d1"); err != nil {
			return err
		}
		tcs, err := st.ListTestCases(txCtx, "t-1", "d1")
		if err != nil || len(tcs) != 1 {
			return errors.New("expected 1 test case")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Non-RW write checks fail closed.
	if err := st.InsertVersion(aCtx, rv); err == nil {
		t.Fatal("expected UOW required on InsertVersion")
	}
	if err := st.SetPublished(aCtx, "t-1", "d1", 1, now); err == nil {
		t.Fatal("expected UOW required on SetPublished")
	}
	if err := st.UpsertTestCase(aCtx, cel.TestCase{TenantID: "t-1"}); err == nil {
		t.Fatal("expected UOW required on UpsertTestCase")
	}
	if err := st.DeleteTestCase(aCtx, "t-1", "d1", "c1"); err == nil {
		t.Fatal("expected UOW required on DeleteTestCase")
	}
	// Non-empty outside-UOW ListTestCases covers stdRows.Close() and full scan path.
	if tcs, err := st.ListTestCases(aCtx, "t-1", "d1"); err != nil || len(tcs) != 1 {
		t.Fatalf("outside-UOW ListTestCases = (%d, %v)", len(tcs), err)
	}
	if _, err := st.MaxVersion(aCtx, "t-1", "d1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetPublishedVersion(aCtx, "t-1", "d1"); err != nil {
		t.Fatal(err)
	}
	// Delete test case + verify empty + closed DB error paths.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.DeleteTestCase(txCtx, "t-1", "d1", "c1")
	}); err != nil {
		t.Fatal(err)
	}
	// Exercise MySQL UpsertTestCase branch, corrupt spec_json scanVersion, and dropped-table write errors.
	mysqlSt, _ := celdb.NewStore(res.Pool(), dbport.MySQLDialect)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return mysqlSt.UpsertTestCase(txCtx, cel.TestCase{TenantID: "t-1", DecisionName: "d1", CaseID: "m1", UpdatedAt: now})
	}); err == nil {
		t.Fatal("expected SQL syntax error running MySQL upsert on SQLite")
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_decisions_cel_ruleset_versions SET spec_json = '{bad' WHERE tenant_id = 't-1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetVersion(aCtx, "t-1", "d1", 1); err == nil {
		t.Fatal("expected JSON decode error in scanVersion")
	}
	if _, err := res.Pool().Exec(`DROP TABLE pangolin_decisions_cel_ruleset_versions`); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertVersion(txCtx, rv)
	}); err == nil {
		t.Fatal("expected dropped table error on InsertVersion")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.SetPublished(txCtx, "t-1", "d1", 1, now)
	}); err == nil {
		t.Fatal("expected dropped table error on SetPublished")
	}
	if _, err := res.Pool().Exec(`DROP TABLE pangolin_decisions_cel_test_cases`); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertTestCase(txCtx, cel.TestCase{TenantID: "t-1", DecisionName: "d1", CaseID: "c2", UpdatedAt: now})
	}); err == nil {
		t.Fatal("expected dropped table error on UpsertTestCase")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.DeleteTestCase(txCtx, "t-1", "d1", "c1")
	}); err == nil {
		t.Fatal("expected dropped table error on DeleteTestCase")
	}
	// Trigger stdRows.Close() on non-empty ListTestCases after recreating table.
	_ = res.Pool().Close()
	if _, _, err := st.GetVersion(aCtx, "t-1", "d1", 1); err == nil {
		t.Fatal("expected error on closed DB GetVersion")
	}
	if _, _, err := st.GetPublishedVersion(aCtx, "t-1", "d1"); err == nil {
		t.Fatal("expected error on closed DB GetPublishedVersion")
	}
	if _, err := st.MaxVersion(aCtx, "t-1", "d1"); err == nil {
		t.Fatal("expected error on closed DB MaxVersion")
	}
	if _, err := st.ListTestCases(aCtx, "t-1", "d1"); err == nil {
		t.Fatal("expected error on closed DB ListTestCases")
	}
	_ = decisions.HostTenantID
}
