package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testScopeProvider struct {
	kinds []string
}

func (p testScopeProvider) Kinds() []string { return p.kinds }
func (p testScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "rev-1"}, nil
}
func (p testScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func orgScopedCtx(t *testing.T, tenantID, kind, scopeID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "service", ID: "saga"}, tenantID, true
		},
		testScopeProvider{kinds: []string{"tenant", "org.enterprise", "org.organization"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: scopeID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestProcessManagerStoreMigrationUpgradeOwnerIsolationClosedUOWAndListLimit(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "pm_reg.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	// 1. Test additive migration upgrade: apply 4800006 first, insert legacy row, then apply 4800012!
	fullFS := pmdb.MigrationsFor(d.Engine)
	raw4800006, err := fs.ReadFile(fullFS, "4800006_processmanager.sql")
	if err != nil {
		t.Fatal(err)
	}
	v1Only := fstest.MapFS{"4800006_processmanager.sql": &fstest.MapFile{Data: raw4800006}}
	mig1, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"pm": v1Only}), 4800006, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig1.Apply(context.Background(), []migration.ModuleMigrations{{Module: "pm", Directory: "pm"}}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	ts := dbport.TimestampParam(d, now)
	if _, err := res.Pool().Exec(
		"INSERT INTO pangolin_processmanager_instances (id, tenant_id, scope_kind, scope_id, process_type, correlation_id, state, version, timeout_token, data_json, completed, failed, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		"legacy-pm-1", "t1", "org.organization", "org-a", "order", "shared-corr", "init", 1, "", `{"payload":{}}`, 0, 0, ts, ts,
	); err != nil {
		t.Fatal(err)
	}

	// Apply 4800012_processmanager_v051.sql!
	mig2, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"pm": fullFS}), 4800012, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig2.Apply(context.Background(), []migration.ModuleMigrations{{Module: "pm", Directory: "pm"}}); err != nil {
		t.Fatal(err)
	}
	if err := mig2.CheckCompatibility(context.Background()); err != nil {
		t.Fatal(err)
	}

	st, err := pmdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	ctxOrgA := orgScopedCtx(t, "t1", "org.organization", "org-a")
	ctxOrgB := orgScopedCtx(t, "t1", "org.organization", "org-b")
	ctxT2 := scopedCtx(t, "t2")

	// Preserved row visible to org-a, invisible to org-b!
	gotA, found, err := st.GetByCorrelation(ctxOrgA, "t1", "order", "shared-corr")
	if err != nil || !found || gotA.ID != "legacy-pm-1" {
		t.Fatalf("org-a GetByCorrelation: %+v found=%v err=%v", gotA, found, err)
	}
	if _, found, err := st.GetByCorrelation(ctxOrgB, "t1", "order", "shared-corr"); err != nil || found {
		t.Fatalf("org-b saw org-a row! found=%v err=%v", found, err)
	}

	// org-b can insert the SAME (tenant_id, process_type, correlation_id) under its own scope!
	instB := processmanager.Instance{
		ID: "pm-org-b", TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-b",
		ProcessType: "order", CorrelationID: "shared-corr", State: "init",
		Version: 1, Data: json.RawMessage(`{"payload":{}}`), CreatedAt: now, UpdatedAt: now,
	}
	// Mismatched scope on Insert / Update rejected with scope.ErrDenied!
	if err := st.Insert(ctxOrgA, instB); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on mismatched Insert, got %v", err)
	}
	if err := st.Insert(ctxOrgB, instB); err != nil {
		t.Fatalf("org-b Insert with same correlation_id failed: %v", err)
	}
	instB.Version = 2
	if err := st.Update(ctxOrgA, instB, 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on mismatched Update, got %v", err)
	}
	if err := st.Update(ctxOrgB, instB, 1); err != nil {
		t.Fatal(err)
	}
	// Cross-tenant queries rejected with scope.ErrDenied!
	if _, _, err := st.GetByCorrelation(ctxT2, "t1", "order", "shared-corr"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant GetByCorrelation: %v", err)
	}
	if _, err := st.List(ctxT2, "t1", "order", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant List: %v", err)
	}
	// List filters strictly by active scope!
	listB, err := st.List(ctxOrgB, "t1", "order", "")
	if err != nil || len(listB) != 1 || listB[0].ID != "pm-org-b" {
		t.Fatalf("org-b List leaked org-a: %+v %v", listB, err)
	}
	// Unscoped GetByCorrelation still works for worker/admin contexts!
	if _, found, err := st.GetByCorrelation(context.Background(), "t1", "order", "shared-corr"); err != nil || !found {
		t.Fatalf("unscoped GetByCorrelation: found=%v err=%v", found, err)
	}

	// 2. Closed UOW context MUST fail closed in runner(ctx) (NEVER fall back to s.DB)!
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
	var closedCtx context.Context
	if err := mgr.Within(ctxOrgB, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		closedCtx = uctx
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Insert(closedCtx, instB); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on Insert, got %v", err)
	}
	if _, _, err := st.GetByCorrelation(closedCtx, "t1", "order", "shared-corr"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on GetByCorrelation, got %v", err)
	}
	if err := st.Update(closedCtx, instB, 2); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on Update, got %v", err)
	}
	if _, err := st.List(closedCtx, "t1", "order", ""); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("expected uow.ErrClosed on List, got %v", err)
	}

	// 3. Bounded List limit (default cap 200)!
	ctxCap := orgScopedCtx(t, "t1", "org.organization", "org-cap")
	for i := range 205 {
		row := processmanager.Instance{
			ID: fmt.Sprintf("pm-cap-%03d", i), TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-cap",
			ProcessType: "bulk", CorrelationID: fmt.Sprintf("corr-%03d", i), State: "open",
			Version: 1, Data: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now.Add(time.Duration(i) * time.Millisecond),
		}
		if err := st.Insert(ctxCap, row); err != nil {
			t.Fatal(err)
		}
	}
	capped, err := st.List(ctxCap, "t1", "bulk", "open")
	if err != nil || len(capped) != 200 {
		t.Fatalf("expected bounded List cap=200, got len=%d err=%v", len(capped), err)
	}

	// 4. ParseTimestamp / ParseBool errors are propagated (not silently swallowed)!
	if _, err := res.Pool().Exec("UPDATE pangolin_processmanager_instances SET created_at = 'bad-ts' WHERE id = 'pm-org-b'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetByCorrelation(ctxOrgB, "t1", "order", "shared-corr"); err == nil {
		t.Fatal("expected ParseTimestamp error on corrupt created_at")
	}
	if _, err := res.Pool().Exec("UPDATE pangolin_processmanager_instances SET created_at = ?, updated_at = 'bad-ts' WHERE id = 'pm-org-b'", ts); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetByCorrelation(ctxOrgB, "t1", "order", "shared-corr"); err == nil {
		t.Fatal("expected ParseTimestamp error on corrupt updated_at")
	}
}
