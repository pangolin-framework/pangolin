package database

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStoreWave2RoleQueriesAndCascadeDelete(t *testing.T) {
	store, db, mgr, boundCtx := newPolicyUOWFixture(t)
	ctx := context.Background()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}

	staticRole, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-static", Name: "Owner", IsStatic: true})
	if err != nil {
		t.Fatal(err)
	}
	custom1, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-c1", Name: "Ops Lead"})
	if err != nil {
		t.Fatal(err)
	}
	custom2, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-c2", Name: "Reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRole(ctx, policy.Role{Scope: t2, ID: "r-t2", Name: "Ops Lead"}); err != nil {
		t.Fatal(err)
	}

	u1 := scope.PrincipalRef{Kind: "user", ID: "u1"}
	u2 := scope.PrincipalRef{Kind: "user", ID: "u2"}
	s1 := scope.PrincipalRef{Kind: "service", ID: "svc1"}
	for _, a := range []policy.RoleAssignment{
		{Scope: t1, Principal: u1, RoleID: staticRole.ID},
		{Scope: t1, Principal: u1, RoleID: custom1.ID},
		{Scope: t1, Principal: u2, RoleID: custom1.ID},
		{Scope: t1, Principal: s1, RoleID: custom1.ID},
		{Scope: t1, Principal: u2, RoleID: custom2.ID},
		{Scope: t2, Principal: u1, RoleID: "r-t2"},
	} {
		if err := store.AssignRole(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderRole, ProviderKey: custom1.ID,
		Permission: "books.read", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. GetRoleByName (case-insensitive & scope-isolated).
	got, err := store.GetRoleByName(ctx, t1, "  ops lead ")
	if err != nil || got.ID != custom1.ID {
		t.Fatalf("GetRoleByName = (%+v, %v)", got, err)
	}
	if _, err := store.GetRoleByName(ctx, t1, "nope"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("GetRoleByName missing = %v", err)
	}

	// 2. RoleHolderCounts, RoleHolders, ListRoleAssignments.
	counts, err := store.RoleHolderCounts(ctx, t1)
	if err != nil || counts[staticRole.ID] != 1 || counts[custom1.ID] != 3 || counts[custom2.ID] != 1 {
		t.Fatalf("RoleHolderCounts = (%v, %v)", counts, err)
	}
	holders, err := store.RoleHolders(ctx, t1, custom1.ID)
	if err != nil || !slices.Equal(holders, []scope.PrincipalRef{s1, u1, u2}) {
		t.Fatalf("RoleHolders = (%v, %v)", holders, err)
	}
	assigns, err := store.ListRoleAssignments(ctx, t1)
	if err != nil || len(assigns) != 5 {
		t.Fatalf("ListRoleAssignments = (%v, %v)", assigns, err)
	}

	// 3. DeleteRoleCascade outside UOW rejects static role & cascades custom1.
	if err := store.DeleteRoleCascade(ctx, t1, staticRole.ID); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("DeleteRoleCascade static = %v, want ErrStaticRole", err)
	}
	if err := store.DeleteRoleCascade(ctx, t1, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("DeleteRoleCascade missing = %v, want ErrNotFound", err)
	}
	if err := store.DeleteRoleCascade(ctx, t1, custom1.ID); err != nil {
		t.Fatalf("DeleteRoleCascade custom1 = %v", err)
	}
	if _, err := store.GetRole(ctx, t1, custom1.ID); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("custom1 still exists: %v", err)
	}
	if rem, _ := store.RoleHolders(ctx, t1, custom1.ID); len(rem) != 0 {
		t.Fatalf("custom1 holders still exist: %v", rem)
	}
	if grants, _ := store.ListGrants(ctx, t1, policy.ProviderRole, custom1.ID); len(grants) != 0 {
		t.Fatalf("custom1 grants still exist: %v", grants)
	}

	// 4. Inside ReadWrite UOW: DeleteRoleCascade rolls back cleanly on error and commits on nil!
	abort := errors.New("abort-cascade")
	if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		if _, err := store.GetRoleByName(uctx, t1, "reviewer"); err != nil {
			return err
		}
		if _, err := store.RoleHolderCounts(uctx, t1); err != nil {
			return err
		}
		if _, err := store.RoleHolders(uctx, t1, custom2.ID); err != nil {
			return err
		}
		if _, err := store.ListRoleAssignments(uctx, t1); err != nil {
			return err
		}
		if err := store.DeleteRoleCascade(uctx, t1, custom2.ID); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatalf("rollback UOW = %v", err)
	}
	if _, err := store.GetRole(ctx, t1, custom2.ID); err != nil {
		t.Fatalf("custom2 should survive rollback: %v", err)
	}
	if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		return store.DeleteRoleCascade(uctx, t1, custom2.ID)
	}); err != nil {
		t.Fatalf("commit UOW cascade = %v", err)
	}
	if _, err := store.GetRole(ctx, t1, custom2.ID); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("custom2 should be deleted after UOW commit: %v", err)
	}

	// 5. ReadOnly UOW rejects DeleteRoleCascade; invalid args & closed DB error paths.
	_ = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		if err := store.DeleteRoleCascade(uctx, t1, staticRole.ID); !errors.Is(err, uow.ErrReadOnly) {
			t.Errorf("ReadOnly DeleteRoleCascade = %v, want ErrReadOnly", err)
		}
		return nil
	})
	if _, err := store.GetRoleByName(nil, t1, "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("GetRoleByName nil = %v", err)
	}
	if _, err := store.RoleHolderCounts(nil, t1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("RoleHolderCounts nil = %v", err)
	}
	if _, err := store.RoleHolders(nil, t1, "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("RoleHolders nil = %v", err)
	}
	if _, err := store.ListRoleAssignments(nil, t1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("ListRoleAssignments nil = %v", err)
	}
	if err := store.DeleteRoleCascade(nil, t1, "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("DeleteRoleCascade nil = %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.GetRoleByName(cctx, t1, "Owner"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetRoleByName canceled = %v", err)
	}
	if _, err := store.RoleHolderCounts(cctx, t1); !errors.Is(err, context.Canceled) {
		t.Fatalf("RoleHolderCounts canceled = %v", err)
	}
	if _, err := store.RoleHolders(cctx, t1, staticRole.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("RoleHolders canceled = %v", err)
	}
	if _, err := store.ListRoleAssignments(cctx, t1); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListRoleAssignments canceled = %v", err)
	}
	if err := store.DeleteRoleCascade(cctx, t1, staticRole.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteRoleCascade canceled = %v", err)
	}

	_ = db.Close()
	if _, err := store.RoleHolderCounts(ctx, t1); err == nil {
		t.Fatal("expected error on closed DB RoleHolderCounts")
	}
	if _, err := store.RoleHolders(ctx, t1, staticRole.ID); err == nil {
		t.Fatal("expected error on closed DB RoleHolders")
	}
	if _, err := store.ListRoleAssignments(ctx, t1); err == nil {
		t.Fatal("expected error on closed DB ListRoleAssignments")
	}
	if err := store.DeleteRoleCascade(ctx, t1, staticRole.ID); err == nil {
		t.Fatal("expected error on closed DB DeleteRoleCascade")
	}
}
