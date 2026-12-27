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
