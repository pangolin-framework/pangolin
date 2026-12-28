package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/scim"
	scimdb "github.com/pangolin-framework/pangolin/modules/scim/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSCIMDBStoreCRUDFilterAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "scim.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"scim": scimdb.MigrationsFor(dbport.EngineSQLite),
	}), 4970005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "scim", Directory: "scim"}}); err != nil {
		t.Fatal(err)
	}
	st, err := scimdb.NewStore(res.Pool(), res.Dialect())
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
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	svc, err := scim.NewService(scim.Config{
		ProviderID: "okta", Store: st, UOW: mgr, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := svc.CreateUser(aCtx, scim.UserResource{
		UserName: "alice@corp.test", ExternalID: "ext-1", DisplayName: "Alice 100%",
		Emails: []scim.EmailValue{{Value: "alice@corp.test", Primary: true}},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	// Duplicate userName rejected.
	if _, err := svc.CreateUser(aCtx, scim.UserResource{UserName: "alice@corp.test"}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("dup CreateUser err = %v, want ErrConflict", err)
	}
	if _, err := svc.CreateUser(aCtx, scim.UserResource{
		UserName: "bob@corp.test", DisplayName: "Bob",
		Emails: []scim.EmailValue{{Value: "bob@corp.test", Primary: true}},
	}); err != nil {
		t.Fatal(err)
	}
	// Filtered SQL query with LIKE escape (% literal!).
	resp, err := svc.ListUsers(aCtx, `displayName co "100%" AND active eq true`, 1, 10)
	if err != nil || resp.TotalResults != 1 {
		t.Fatalf("filtered ListUsers = (%+v, %v)", resp, err)
	}
	// Group CRUD + ListUserGroups + DeleteUser cascading membership removal.
	g, err := svc.CreateGroup(aCtx, scim.GroupResource{
		DisplayName: "Eng", ExternalID: "g-1", RoleIDs: []string{"r_eng"},
		Members: []scim.GroupMember{{Value: u1.ID, Display: "Alice"}},
	})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	ug, err := st.ListUserGroups(aCtx, "t-1", u1.ID)
	if err != nil || len(ug) != 1 || ug[0].ID != g.ID {
		t.Fatalf("ListUserGroups = (%+v, %v)", ug, err)
	}
	if err := svc.DeleteUser(aCtx, u1.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if err := svc.DeleteGroup(aCtx, g.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	// Cross-tenant denied.
	if _, _, err := st.GetUser(aCtx, "t-other", u1.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant GetUser err = %v, want scope.ErrDenied", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(scimdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
}
