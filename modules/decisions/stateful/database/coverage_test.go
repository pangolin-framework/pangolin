package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	stfdb "github.com/pangolin-framework/pangolin/modules/decisions/stateful/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStatefulDBStoreFullCoverage(t *testing.T) {
	ctx := context.Background()
	if _, err := stfdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatalf("nil DB err = %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "stfcov.db"), MaxOpen: 2})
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
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()
	due := now.Add(-time.Minute)

	// Unscoped calls fail closed.
	if _, _, err := st.GetSubjectState(ctx, "r1", "s1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.UpsertSubjectState(ctx, stateful.SubjectState{}, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := st.CountActiveSubjects(ctx, "r1", "g1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := st.ListDueSubjects(ctx, now, 10); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, _, err := st.GetGroupState(ctx, "r1", "g1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.UpsertGroupState(ctx, stateful.GroupState{}, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}

	// Missing subject/group reads.
	if _, ok, err := st.GetSubjectState(aCtx, "r1", "s1"); err != nil || ok {
		t.Fatalf("missing subject = (%v, %v)", ok, err)
	}
	if _, ok, err := st.GetGroupState(aCtx, "r1", "g1"); err != nil || ok {
		t.Fatalf("missing group = (%v, %v)", ok, err)
	}

	subj := stateful.SubjectState{
		RuleID: "r1", SubjectKey: "s1", GroupKey: "g1", State: stateful.StateActive,
		PendingSince: &now, ClearSince: &now, ActiveSince: &now, LastObservedAt: &now,
		LastEventTime: &now, WindowHits: []time.Time{now}, DueAt: &due,
		TransitionSeq: 1, LastDecisionID: "d1", LastEvaluatedAt: &now,
	}
	grp := stateful.GroupState{
		RuleID: "r1", GroupKey: "g1", State: stateful.StateActive, ActiveCount: 1,
		ClearSince: &now, TransitionSeq: 1, DueAt: &due, LastEvaluatedAt: &now,
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertSubjectState(txCtx, subj, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertSubjectState(txCtx, subj, 0)
	}); !errors.Is(err, stateful.ErrConflict) {
		t.Fatalf("expected duplicate subject ErrConflict, got %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertSubjectState(txCtx, subj, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertSubjectState(txCtx, subj, 99)
	}); !errors.Is(err, stateful.ErrConflict) {
		t.Fatalf("expected stale subject ErrConflict, got %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertGroupState(txCtx, grp, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertGroupState(txCtx, grp, 0)
	}); !errors.Is(err, stateful.ErrConflict) {
		t.Fatalf("expected duplicate group ErrConflict, got %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertGroupState(txCtx, grp, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpsertGroupState(txCtx, grp, 99)
	}); !errors.Is(err, stateful.ErrConflict) {
		t.Fatalf("expected stale group ErrConflict, got %v", err)
	}
	// Read inside ReadOnly UOW.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		gotS, ok, err := st.GetSubjectState(txCtx, "r1", "s1")
		if err != nil || !ok || len(gotS.WindowHits) != 1 || gotS.Version != 2 {
			return errors.New("bad subject read")
		}
		gotG, ok, err := st.GetGroupState(txCtx, "r1", "g1")
		if err != nil || !ok || gotG.Version != 2 {
			return errors.New("bad group read")
		}
		if cnt, err := st.CountActiveSubjects(txCtx, "r1", "g1"); err != nil || cnt != 1 {
			return errors.New("bad count")
		}
		dueList, err := st.ListDueSubjects(txCtx, now, 10)
		if err != nil || len(dueList) != 1 {
			return errors.New("bad due list")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Outside ReadOnly UOW reads.
	if _, _, err := st.GetSubjectState(aCtx, "r1", "s1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetGroupState(aCtx, "r1", "g1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListDueSubjects(aCtx, now, 0); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(stfdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	// Non-RW writes fail closed + closed-DB read errors.
	if err := st.UpsertSubjectState(aCtx, subj, 0); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.UpsertGroupState(aCtx, grp, 0); err == nil {
		t.Fatal("expected UOW required")
	}
	// Corrupt timestamps trigger parseOptTS / scanSubject / GetGroupState errors.
	if _, err := res.Pool().Exec(`UPDATE pangolin_decisions_stateful_subject_states SET pending_since = 'not-a-ts' WHERE rule_id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetSubjectState(aCtx, "r1", "s1"); err == nil {
		t.Fatal("expected parseOptTS error in GetSubjectState")
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_decisions_stateful_subject_states SET pending_since = NULL, last_evaluated_at = 'not-a-ts' WHERE rule_id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListDueSubjects(aCtx, now, 10); err == nil {
		t.Fatal("expected due scan error")
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_decisions_stateful_group_states SET last_evaluated_at = 'not-a-ts' WHERE rule_id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetGroupState(aCtx, "r1", "g1"); err == nil {
		t.Fatal("expected parseOptTS error in GetGroupState")
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetSubjectState(aCtx, "r1", "s1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.GetGroupState(aCtx, "r1", "g1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.CountActiveSubjects(aCtx, "r1", "g1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListDueSubjects(aCtx, now, 10); err == nil {
		t.Fatal("expected closed DB error")
	}
}
