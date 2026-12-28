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
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func TestWorkflowDynamicDefinitionsAndVersionPinning(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wfdyn.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wf": wfdb.MigrationsFor(d.Engine)}), 4960009, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(ctx, []migration.ModuleMigrations{{Module: "wf", Directory: "wf"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := wfdb.NewStore(res.Pool(), d)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	aCtx := scopedCtx(t, "t1")
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	// Invalid spec rejected.
	if err := st.PublishDefinition(aCtx, workflow.DefinitionSpec{Name: "", Version: 0}, "alice", now); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	spec1 := workflow.DefinitionSpec{
		Name: "po_wf", Version: 1, FirstStep: "s1",
		Steps: []workflow.StepSpec{{Name: "s1", Kind: "task", Activity: "approve"}},
	}
	spec2 := workflow.DefinitionSpec{
		Name: "po_wf", Version: 2, FirstStep: "s1",
		Steps: []workflow.StepSpec{{Name: "s1", Kind: "task", Activity: "approve_v2"}},
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.PublishDefinition(uCtx, spec1, "alice", now); err != nil {
			return err
		}
		return st.PublishDefinition(uCtx, spec2, "bob", now.Add(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate version returns ErrConflict.
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.PublishDefinition(uCtx, spec1, "alice", now)
	})
	if !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("duplicate version = %v, want ErrConflict", err)
	}
	got1, ok, err := st.GetDefinition(aCtx, "po_wf", 1)
	if err != nil || !ok || got1.Version != 1 || got1.Steps[0].Activity != "approve" {
		t.Fatalf("GetDefinition(1) = (%+v, %v, %v)", got1, ok, err)
	}
	if _, ok, err := st.GetDefinition(aCtx, "po_wf", 99); err != nil || ok {
		t.Fatalf("missing version = (%v, %v)", ok, err)
	}
	latest, ok, err := st.GetLatestDefinition(aCtx, "po_wf")
	if err != nil || !ok || latest.Version != 2 {
		t.Fatalf("GetLatestDefinition = (%+v, %v, %v)", latest, ok, err)
	}
	if _, ok, err := st.GetLatestDefinition(aCtx, "nope"); err != nil || ok {
		t.Fatalf("missing latest = (%v, %v)", ok, err)
	}
	// A version sequence may switch either way, without changing pinned graphs.
	historical, ok, err := st.GetConditionalDefinition(aCtx, "po_wf", 1)
	if err != nil || !ok || historical.Steps[0].StepSpec != spec1.Steps[0] {
		t.Fatal(historical, ok, err)
	}
	spec3 := workflow.ConditionalDefinitionSpec{Name: "po_wf", Version: 3, FirstStep: "route", Steps: []workflow.ConditionalStepSpec{
		{StepSpec: workflow.StepSpec{Name: "route", Kind: "branch"}, Cases: []workflow.BranchCase{{Condition: "true", NextStep: "s1"}}, DefaultNextStep: "s1"},
		{StepSpec: spec1.Steps[0]},
	}}
	publish := func(write func(context.Context) error) error {
		return mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, write)
	}
	start := make(chan struct{})
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			<-start
			results <- publish(func(c context.Context) error { return st.PublishConditionalDefinition(c, spec3, "alice", now) })
		}()
	}
	close(start)
	won := 0
	for range cap(results) {
		if err := <-results; err == nil {
			won++
		} else if !errors.Is(err, workflow.ErrConflict) {
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("%d published", won)
	}
	if _, ok, e := st.GetDefinition(aCtx, "po_wf", 3); ok || !errors.Is(e, workflow.ErrInvalid) {
		t.Fatal("lost cases", e)
	}
	if _, ok, e := st.GetLatestDefinition(aCtx, "po_wf"); ok || !errors.Is(e, workflow.ErrInvalid) {
		t.Fatal("lost latest cases", e)
	}
	if _, ok, e := st.GetLatestConditionalDefinition(scopedCtx(t, "t2"), "po_wf"); ok || e != nil {
		t.Fatal("scope leak", e)
	}
	branched, ok, e := st.GetLatestConditionalDefinition(aCtx, "po_wf")
	if !ok || e != nil || branched.Steps[0].Cases[0] != spec3.Steps[0].Cases[0] || branched.Steps[0].DefaultNextStep != "s1" {
		t.Fatal(branched, e)
	}
	reg := workflow.NewActivityRegistry()
	if err := reg.Register("approve", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, e := workflow.CompileDefinitionSpecWithConditions(branched, reg, alwaysTrue{}); e != nil {
		t.Fatal(e)
	}
	spec4 := spec1
	spec4.Version = 4
	if e := publish(func(c context.Context) error { return st.PublishDefinition(c, spec4, "alice", now) }); e != nil {
		t.Fatal(e)
	}
	if latest, ok, e := st.GetLatestDefinition(aCtx, "po_wf"); !ok || e != nil || latest.Version != 4 {
		t.Fatal(latest, e)
	}
	if pinned, ok, e := st.GetConditionalDefinition(aCtx, "po_wf", 3); !ok || e != nil || pinned.Steps[0].Cases[0].Condition != "true" {
		t.Fatal(pinned, e)
	}
	// Instance.DefinitionVersion round-trips through InsertInstance & GetInstance.
	inst := workflow.Instance{
		ID: "i-ver", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowName: "po_wf", DefinitionVersion: 2, Status: workflow.StatusRunning,
		CurrentStep: "s1", StateJSON: `{}`, StateFormat: workflow.StateFormatV1,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertInstance(aCtx, inst); err != nil {
		t.Fatal(err)
	}
	gotInst, ok, err := st.GetInstance(aCtx, "t1", "i-ver")
	if err != nil || !ok || gotInst.DefinitionVersion != 2 {
		t.Fatalf("gotInst = (%+v, %v, %v), want DefinitionVersion=2", gotInst, ok, err)
	}
}

type alwaysTrue struct{}

func (alwaysTrue) CompileCondition(string) (func(context.Context, *workflow.StepContext) (bool, error), error) {
	return func(context.Context, *workflow.StepContext) (bool, error) { return true, nil }, nil
}
