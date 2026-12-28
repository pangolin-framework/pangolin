package scim_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/scim"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSCIMExtraEdgeCases(t *testing.T) {
	// MemoryStore conflict/not-found/pagination branches.
	ms := scim.NewMemoryStore()
	ctx := context.Background()
	a := true
	u := scim.UserResource{TenantID: "t-1", ID: "u1", UserName: "alice@x", Active: &a, Version: 1, EnterpriseUser: &scim.EnterpriseUser{Department: "d", Manager: &scim.ManagerRef{Value: "m1"}}}
	if err := ms.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := ms.CreateUser(ctx, u); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("dup id")
	}
	if err := ms.CreateUser(ctx, scim.UserResource{TenantID: "t-1", ID: "u2", UserName: "ALICE@X", Version: 1}); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("dup username")
	}
	if err := ms.UpdateUser(ctx, scim.UserResource{TenantID: "t-1", ID: "missing"}, 1); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatal("update missing")
	}
	if err := ms.UpdateUser(ctx, u, 99); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("update version mismatch")
	}
	_ = ms.CreateUser(ctx, scim.UserResource{TenantID: "t-1", ID: "u3", UserName: "bob@x", Version: 1})
	if err := ms.UpdateUser(ctx, scim.UserResource{TenantID: "t-1", ID: "u3", UserName: "alice@x", Version: 1}, 1); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("update dup username")
	}
	if err := ms.DeleteUser(ctx, "t-1", "missing", 1, nil); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatal("delete missing")
	}
	// Out-of-bounds slicePage.
	if items, tot, err := ms.ListUsers(ctx, "t-1", scim.ListQuery{StartIndex: 99, Count: 10}); err != nil || tot != 2 || len(items) != 0 {
		t.Fatalf("oob ListUsers = (%d, %d, %v)", len(items), tot, err)
	}
	// Group duplicates & conflicts.
	g := scim.GroupResource{TenantID: "t-1", ID: "g1", DisplayName: "Eng", Version: 1}
	_ = ms.CreateGroup(ctx, g)
	if err := ms.CreateGroup(ctx, g); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("dup group id")
	}
	if err := ms.CreateGroup(ctx, scim.GroupResource{TenantID: "t-1", ID: "g2", DisplayName: "ENG", Version: 1}); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("dup group name")
	}
	if err := ms.UpdateGroup(ctx, scim.GroupResource{TenantID: "t-1", ID: "missing"}, 1); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatal("upd missing group")
	}
	if err := ms.UpdateGroup(ctx, g, 99); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("upd group version")
	}
	_ = ms.CreateGroup(ctx, scim.GroupResource{TenantID: "t-1", ID: "g3", DisplayName: "Ops", Version: 1})
	if err := ms.UpdateGroup(ctx, scim.GroupResource{TenantID: "t-1", ID: "g3", DisplayName: "eng", Version: 1}, 1); !errors.Is(err, scim.ErrConflict) {
		t.Fatal("upd dup group name")
	}
	if err := ms.DeleteGroup(ctx, "t-1", "missing", 1); !errors.Is(err, scim.ErrVersionConflict) {
		t.Fatal("del missing group")
	}
	// Filter compile errors & eval mismatches.
	if _, err := scim.CompileFilterSQL(&scim.FilterAttrExpr{Attr: "x", Op: "eq", Value: "a"}, map[string]scim.FilterColumn{}); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected unmapped column err")
	}
	if _, err := scim.CompileFilterSQL(&scim.FilterAttrExpr{Attr: "userName", Op: "co", Value: 123}, map[string]scim.FilterColumn{"userName": {Column: "user_name"}}); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected non-string co err")
	}
	if _, err := scim.CompileFilterSQL(&scim.FilterAttrExpr{Attr: "userName", Op: "bogus"}, map[string]scim.FilterColumn{"userName": {Column: "user_name"}}); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected bogus op err")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "active", Op: "eq", Value: "true"}, u) {
		t.Fatal("expected bool/string mismatch false")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "active", Op: "gt", Value: true}, u) {
		t.Fatal("expected bool gt false")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "userName", Op: "eq", Value: 123}, u) {
		t.Fatal("expected string/int mismatch false")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "externalId", Op: "ne", Value: "x"}, u) != true {
		t.Fatal("expected absent ne true")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "externalId", Op: "eq", Value: nil}, u) != true {
		t.Fatal("expected absent eq null true")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "userName", Op: "ne", Value: nil}, u) != true {
		t.Fatal("expected present ne null true")
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "userName", Op: "gt", Value: nil}, u) {
		t.Fatal("expected gt null false")
	}
	if scim.EvalUserFilter(nil, u) != true {
		t.Fatal("expected nil filter true")
	}
	// PrimaryEmail fallback to non-primary & empty.
	if (scim.UserResource{Emails: []scim.EmailValue{{Value: "fb@x"}}}).PrimaryEmail() != "fb@x" {
		t.Fatal("expected fallback email")
	}
	if (scim.UserResource{}).PrimaryEmail() != "" {
		t.Fatal("expected empty email")
	}
	// Service with UOW joining + no RoleMapper (uses GroupResource.RoleIDs).
	res, _ := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	defer func() { _ = res.Pool().Close() }()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	grants := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	svc, _ := scim.NewService(scim.Config{
		ProviderID: "okta", Store: scim.NewMemoryStore(), Grants: grants, UOW: mgr, Clock: clk, MaxPageSize: 9999,
	})
	tCtx := bindTenant(t, "t-u")
	tScope := scope.ScopeRef{TenantID: "t-u", Kind: "tenant", ID: "t-u"}
	_, _ = grants.CreateRole(tCtx, policy.Role{Scope: tScope, ID: "r_direct", Name: "r_direct"})
	if err := mgr.Within(tCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		su, err := svc.CreateUser(txCtx, scim.UserResource{UserName: "direct@x", DisplayName: "D"})
		if err != nil {
			return err
		}
		_, err = svc.CreateGroup(txCtx, scim.GroupResource{DisplayName: "Direct", RoleIDs: []string{"r_direct"}, Members: []scim.GroupMember{{Value: su.ID}}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Missing/syntax error paths on service.
	if _, err := svc.CreateUser(tCtx, scim.UserResource{}); !errors.Is(err, scim.ErrInvalidSyntax) {
		t.Fatal("expected syntax err")
	}
	if _, err := svc.ReplaceUser(tCtx, "x", scim.UserResource{}); !errors.Is(err, scim.ErrInvalidSyntax) {
		t.Fatal("expected syntax err")
	}
	if _, err := svc.ReplaceUser(tCtx, "missing", scim.UserResource{UserName: "a@x"}); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	if _, err := svc.PatchUser(tCtx, "missing", nil); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	if err := svc.DeleteUser(tCtx, "missing"); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	if _, err := svc.CreateGroup(tCtx, scim.GroupResource{}); !errors.Is(err, scim.ErrInvalidSyntax) {
		t.Fatal("expected syntax err")
	}
	if _, err := svc.ReplaceGroup(tCtx, "x", scim.GroupResource{}); !errors.Is(err, scim.ErrInvalidSyntax) {
		t.Fatal("expected syntax err")
	}
	if _, err := svc.ReplaceGroup(tCtx, "missing", scim.GroupResource{DisplayName: "G"}); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	if _, err := svc.PatchGroup(tCtx, "missing", nil); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	if _, err := svc.ListUsers(tCtx, `userName eq "x"`, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListGroups(tCtx, `displayName eq "x"`, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListUsers(tCtx, `badattr eq "x"`, 1, 10); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected invalid filter")
	}
	if _, err := svc.ListGroups(tCtx, `badattr eq "x"`, 1, 10); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected invalid filter")
	}
	if _, err := svc.ListUsers(context.Background(), "", 1, 10); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.ListGroups(context.Background(), "", 1, 10); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.CreateGroup(context.Background(), scim.GroupResource{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.GetGroup(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.ReplaceGroup(context.Background(), "x", scim.GroupResource{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.PatchGroup(context.Background(), "x", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := svc.DeleteGroup(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.CreateUser(context.Background(), scim.UserResource{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.ReplaceUser(context.Background(), "x", scim.UserResource{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.PatchUser(context.Background(), "x", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := svc.DeleteUser(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := scim.EvalGroupFilter(nil, scim.GroupResource{}), error(nil); err != nil {
		t.Fatal(err)
	}
	if scim.EvalUserFilter(&scim.FilterAttrExpr{Attr: "unknown", Op: "pr"}, u) {
		t.Fatal("expected false")
	}
	if scim.EvalGroupFilter(&scim.FilterAttrExpr{Attr: "unknown", Op: "pr"}, g) {
		t.Fatal("expected false")
	}
	if _, err := scim.CompileFilterSQL(&scim.FilterNotExpr{Inner: &scim.FilterAttrExpr{Attr: "x", Op: "eq", Value: 1}}, nil); err == nil {
		t.Fatal("expected err")
	}
}
