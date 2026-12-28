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

func TestSCIMDBStoreAdditionalCoverage(t *testing.T) {
	ctx := context.Background()
	if _, err := scimdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, scim.ErrInvalid) {
		t.Fatalf("nil DB err = %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "scimcov.db"), MaxOpen: 2})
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
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()
	svc, _ := scim.NewService(scim.Config{ProviderID: "okta", Store: st, UOW: mgr, Clock: clock.NewFake(now)})

	u, err := svc.CreateUser(aCtx, scim.UserResource{
		UserName: "u1@corp.test", DisplayName: "U1",
		Emails: []scim.EmailValue{{Value: "u1@corp.test", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// ReplaceUser exercises UpdateUser; stale version returns ErrConflict.
	if _, err := svc.ReplaceUser(aCtx, u.ID, scim.UserResource{UserName: "u1@corp.test", DisplayName: "U1b"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateUser(txCtx, u, 99)
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("stale UpdateUser err = %v", err)
	}
	// Missing DeleteUser / GetGroup / DeleteGroup.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := st.DeleteUser(txCtx, "t-1", "none", 1, nil); !errors.Is(err, scim.ErrVersionConflict) {
			return errors.New("expected DeleteUser ErrNotFound")
		}
		if err := st.DeleteGroup(txCtx, "t-1", "none", 1); !errors.Is(err, scim.ErrVersionConflict) {
			return errors.New("expected DeleteGroup ErrNotFound")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.GetGroup(aCtx, "t-1", "none"); err != nil || ok {
		t.Fatalf("missing GetGroup = (%v, %v)", ok, err)
	}
	g, err := svc.CreateGroup(aCtx, scim.GroupResource{DisplayName: "Eng", ExternalID: "ge1", Members: []scim.GroupMember{{Value: u.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceGroup(aCtx, g.ID, scim.GroupResource{DisplayName: "Eng2", ExternalID: "ge1"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateGroup(txCtx, g, 99)
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("stale UpdateGroup err = %v", err)
	}
	// ListGroups with filter + ReadOnly UOW.
	list, err := svc.ListGroups(aCtx, `displayName sw "Eng"`, 1, 10)
	if err != nil || list.TotalResults != 1 {
		t.Fatalf("ListGroups = (%+v, %v)", list, err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, _, err := st.ListGroups(txCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err != nil {
			return err
		}
		if _, _, err := st.ListUsers(txCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Unscoped & non-RW guards.
	if _, _, err := st.GetUser(ctx, "t-1", u.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, _, err := st.ListGroups(ctx, "t-1", scim.ListQuery{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.CreateUser(ctx, u); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied CreateUser")
	}
	if err := st.UpdateUser(ctx, u, 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied UpdateUser")
	}
	if err := st.DeleteUser(ctx, "t-1", u.ID, 1, nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied DeleteUser")
	}
	if err := st.CreateGroup(ctx, g); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied CreateGroup")
	}
	if err := st.UpdateGroup(ctx, g, 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied UpdateGroup")
	}
	if err := st.DeleteGroup(ctx, "t-1", g.ID, 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied DeleteGroup")
	}
	if err := st.RemoveUserFromAllGroups(ctx, "t-1", u.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied RemoveUserFromAllGroups")
	}
	if err := st.CreateUser(aCtx, u); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.CreateGroup(aCtx, g); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.UpdateUser(aCtx, u, 1); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.DeleteUser(aCtx, "t-1", u.ID, 1, nil); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.UpdateGroup(aCtx, g, 1); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.DeleteGroup(aCtx, "t-1", g.ID, 1); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.RemoveUserFromAllGroups(aCtx, "t-1", u.ID); err == nil {
		t.Fatal("expected UOW required")
	}
	// Duplicate group & RemoveUserFromAllGroups & closed-DB error paths.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.CreateGroup(txCtx, scim.GroupResource{TenantID: "t-1", ID: "dup-g", DisplayName: "Eng2", Version: 1})
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("dup CreateGroup err = %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.CreateUser(txCtx, scim.UserResource{TenantID: "t-1", ID: "dup-u", UserName: "u1@corp.test", Version: 1})
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("dup CreateUser err = %v", err)
	}
	if _, err := st.ListUserGroups(ctx, "t-1", u.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, _, err := st.ListUsers(ctx, "t-1", scim.ListQuery{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, _, err := st.GetGroup(ctx, "t-1", g.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	// Empty ListUserGroups
	if gs, err := st.ListUserGroups(aCtx, "t-1", "no-such-user"); err != nil || len(gs) != 0 {
		t.Fatalf("empty ListUserGroups = (%+v, %v)", gs, err)
	}
	// UpdateUser & UpdateGroup unique violations + corrupt JSON + dropped-table error branches.
	u2, _ := svc.CreateUser(aCtx, scim.UserResource{UserName: "u2@corp.test"})
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		dup := u2
		dup.UserName = "u1@corp.test"
		return st.UpdateUser(txCtx, dup, u2.Version)
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("dup UpdateUser err = %v", err)
	}
	g2, _ := svc.CreateGroup(aCtx, scim.GroupResource{DisplayName: "Sales"})
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		dup := g2
		dup.DisplayName = "Eng2"
		return st.UpdateGroup(txCtx, dup, g2.Version)
	}); !errors.Is(err, scim.ErrConflict) {
		t.Fatalf("dup UpdateGroup err = %v", err)
	}
	// Cover valid outside-UOW ListUsers/ListGroups/ListUserGroups + RemoveUserFromAllGroups BEFORE corrupting rows!
	u3, err := svc.CreateUser(aCtx, scim.UserResource{UserName: "u3@corp.test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		g3 := scim.GroupResource{TenantID: "t-1", ID: "g-rem", DisplayName: "Rem", Members: []scim.GroupMember{{Value: u3.ID}}, Version: 1}
		if err := st.CreateGroup(txCtx, g3); err != nil {
			return err
		}
		return st.RemoveUserFromAllGroups(txCtx, "t-1", u3.ID)
	}); err != nil {
		t.Fatalf("RemoveUserFromAllGroups: %v", err)
	}
	if _, _, err := st.ListUsers(aCtx, "t-1", scim.ListQuery{StartIndex: 0, Count: 10}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ListGroups(aCtx, "t-1", scim.ListQuery{StartIndex: 0, Count: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListUserGroups(aCtx, "t-1", u3.ID); err != nil {
		t.Fatal(err)
	}
	// Duplicate group member hits syncGroupMembersTx insert error cleanly.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.CreateGroup(txCtx, scim.GroupResource{
			TenantID: "t-1", ID: "g-dup-mem", DisplayName: "DupMem", Version: 1,
			Members: []scim.GroupMember{{Value: u3.ID}, {Value: u3.ID}},
		})
	}); err == nil {
		t.Fatal("expected duplicate member insert error")
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_scim_users SET resource_json = '{bad' WHERE id = ?`, u2.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetUser(aCtx, "t-1", u2.ID); err == nil {
		t.Fatal("expected corrupt user JSON error")
	}
	if _, _, err := st.ListUsers(aCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err == nil {
		t.Fatal("expected corrupt user list JSON error")
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_scim_groups SET resource_json = '{bad' WHERE id = ?`, g2.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetGroup(aCtx, "t-1", g2.ID); err == nil {
		t.Fatal("expected corrupt group JSON error")
	}
	if _, _, err := st.ListGroups(aCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err == nil {
		t.Fatal("expected corrupt group list JSON error")
	}
	// Corrupt group JSON in ListUserGroups + RemoveUserFromAllGroups.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.CreateGroup(txCtx, scim.GroupResource{
			TenantID: "t-1", ID: "g-bad-mem", DisplayName: "BadMem", Version: 1,
			Members: []scim.GroupMember{{Value: u3.ID}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().Exec(`UPDATE pangolin_scim_groups SET resource_json = '{bad' WHERE id = 'g-bad-mem'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListUserGroups(aCtx, "t-1", u3.ID); err == nil {
		t.Fatal("expected corrupt ListUserGroups JSON error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.RemoveUserFromAllGroups(txCtx, "t-1", u3.ID)
	}); err == nil {
		t.Fatal("expected corrupt RemoveUserFromAllGroups error")
	}
	if _, _, err := st.ListUsers(aCtx, "t-1", scim.ListQuery{Filter: &scim.FilterAttrExpr{Attr: "bogus", Op: "eq", Value: "x"}}); err == nil {
		t.Fatal("expected invalid filter column error")
	}
	if _, _, err := st.ListGroups(aCtx, "t-1", scim.ListQuery{Filter: &scim.FilterAttrExpr{Attr: "bogus", Op: "eq", Value: "x"}}); err == nil {
		t.Fatal("expected invalid group filter column error")
	}
	if _, err := res.Pool().Exec(`DROP TABLE pangolin_scim_group_members; DROP TABLE pangolin_scim_users; DROP TABLE pangolin_scim_groups`); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context) error{
		func(c context.Context) error { return st.CreateUser(c, u) },
		func(c context.Context) error { return st.UpdateUser(c, u, 1) },
		func(c context.Context) error { return st.DeleteUser(c, "t-1", u.ID, 1, nil) },
		func(c context.Context) error { return st.CreateGroup(c, g) },
		func(c context.Context) error { return st.UpdateGroup(c, g, 1) },
		func(c context.Context) error { return st.DeleteGroup(c, "t-1", g.ID, 1) },
		func(c context.Context) error { return st.RemoveUserFromAllGroups(c, "t-1", u.ID) },
	} {
		_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn)
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetUser(aCtx, "t-1", u.ID); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.ListUsers(aCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.GetGroup(aCtx, "t-1", g.ID); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.ListGroups(aCtx, "t-1", scim.ListQuery{StartIndex: 1, Count: 10}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListUserGroups(aCtx, "t-1", u.ID); err == nil {
		t.Fatal("expected closed DB error")
	}
}
