package database_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	stfdb "github.com/pangolin-framework/pangolin/modules/decisions/stateful/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStatefulDBStoreRoundTripAndMigrations(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "stf.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"stateful": stfdb.MigrationsFor(dbport.EngineSQLite),
	}), 4970003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "stateful", Directory: "stateful"}}); err != nil {
		t.Fatal(err)
	}
	st, err := stfdb.NewStore(res.Pool(), res.Dialect())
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
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	due := now.Add(time.Minute)

	if err := uowMgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := st.UpsertSubjectState(txCtx, stateful.SubjectState{
			RuleID: "r1", SubjectKey: "s1", GroupKey: "g1", State: stateful.StateActive, DueAt: &due, TransitionSeq: 1,
		}, 0); err != nil {
			return err
		}
		if err := st.UpsertGroupState(txCtx, stateful.GroupState{
			RuleID: "r1", GroupKey: "g1", State: stateful.StateActive, ActiveCount: 1, TransitionSeq: 1,
		}, 0); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cnt, err := st.CountActiveSubjects(aCtx, "r1", "g1")
	if err != nil || cnt != 1 {
		t.Fatalf("CountActiveSubjects = (%d, %v), want 1", cnt, err)
	}
	dueRows, err := st.ListDueSubjects(aCtx, due.Add(time.Second), 10)
	if err != nil || len(dueRows) != 1 {
		t.Fatalf("ListDueSubjects = (%+v, %v)", dueRows, err)
	}
	gs, ok, err := st.GetGroupState(aCtx, "r1", "g1")
	if err != nil || !ok || gs.ActiveCount != 1 {
		t.Fatalf("GetGroupState = (%+v, %v, %v)", gs, ok, err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(stfdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
}
