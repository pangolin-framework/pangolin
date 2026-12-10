package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// D-14: Role assignments track independent ownership origins (manual vs IdP A
// vs IdP B). Syncing or revoking one origin never strips roles still held by
// manual assignment or another IdP; PrincipalRoleIDs, RoleHolders, and
// RoleHolderCounts return distinct unions across origins.
func TestAuditD14RoleAssignmentMultiOriginOwnership(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "policy_origin.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"policy": policydb.MigrationsFor(d.Engine),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "policy", Directory: "policy"}}); err != nil {
		t.Fatal(err)
	}
	st, err := policydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	for _, rid := range []string{"r-admin", "r-editor", "r-viewer"} {
		if _, err := st.CreateRole(ctx, policy.Role{Scope: t1, ID: rid, Name: rid}); err != nil {
			t.Fatal(err)
		}
	}

	// Admin manually grants r-admin and r-editor.
	if err := st.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-admin"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-editor"}); err != nil {
		t.Fatal(err)
	}
	// IdP A grants r-editor + r-viewer.
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpA:g1", []string{"r-editor", "r-viewer"}); err != nil {
		t.Fatal(err)
	}
	// IdP B also grants r-viewer.
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpB:g1", []string{"r-viewer"}); err != nil {
		t.Fatal(err)
	}

	// Effective roles are deduplicated union across all origins.
	roles, err := st.PrincipalRoleIDs(ctx, t1, alice)
	if err != nil || !slices.Equal(roles, []string{"r-admin", "r-editor", "r-viewer"}) {
		t.Fatalf("PrincipalRoleIDs = (%v, %v)", roles, err)
	}
	// Distinct holder count for r-editor and r-viewer MUST be 1 (not 2!).
	counts, err := st.RoleHolderCounts(ctx, t1)
	if err != nil || counts["r-editor"] != 1 || counts["r-viewer"] != 1 || counts["r-admin"] != 1 {
		t.Fatalf("RoleHolderCounts = (%v, %v)", counts, err)
	}
	holders, err := st.RoleHolders(ctx, t1, "r-viewer")
	if err != nil || len(holders) != 1 || holders[0] != alice {
		t.Fatalf("RoleHolders = (%v, %v)", holders, err)
	}

	// IdP A drops all roles -> r-editor MUST survive (manual), r-viewer MUST survive (IdP B)!
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpA:g1", nil); err != nil {
		t.Fatal(err)
	}
	roles, err = st.PrincipalRoleIDs(ctx, t1, alice)
	if err != nil || !slices.Equal(roles, []string{"r-admin", "r-editor", "r-viewer"}) {
		t.Fatalf("after IdP A cleared, PrincipalRoleIDs = (%v, %v)", roles, err)
	}

	// IdP B drops r-viewer -> now r-viewer is revoked, while manual r-admin & r-editor survive!
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpB:g1", nil); err != nil {
		t.Fatal(err)
	}
	roles, err = st.PrincipalRoleIDs(ctx, t1, alice)
	if err != nil || !slices.Equal(roles, []string{"r-admin", "r-editor"}) {
		t.Fatalf("after IdP B cleared, PrincipalRoleIDs = (%v, %v)", roles, err)
	}

	// SyncOriginRoles with non-existent role fails atomically without losing existing roles.
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpA:g1", []string{"r-viewer"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:idpA:g1", []string{"no-such-role"}); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("SyncOriginRoles missing role = %v, want ErrNotFound", err)
	}
	roles, err = st.PrincipalRoleIDs(ctx, t1, alice)
	if err != nil || !slices.Equal(roles, []string{"r-admin", "r-editor", "r-viewer"}) {
		t.Fatalf("failed SyncOriginRoles mutated existing state: %v", roles)
	}

	// Validation & UOW branches for SyncOriginRoles / AssignRole / UnassignRoleByOrigin.
	longOrigin := string(make([]byte, policy.MaxOriginLength+1))
	if err := st.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-admin", Origin: longOrigin}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("AssignRole long origin = %v", err)
	}
	if err := st.UnassignRoleByOrigin(ctx, t1, alice, "r-admin", longOrigin); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("UnassignRoleByOrigin long origin = %v", err)
	}
	if err := st.SyncOriginRoles(nil, t1, alice, "oidc:a", nil); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("SyncOriginRoles nil ctx = %v", err)
	}
	if err := st.SyncOriginRoles(ctx, t1, alice, "", nil); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("SyncOriginRoles empty origin = %v", err)
	}
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:a", []string{""}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("SyncOriginRoles empty role = %v", err)
	}
	if list, err := st.ListRoleAssignments(ctx, t1); err != nil || len(list) == 0 {
		t.Fatalf("ListRoleAssignments = (%+v, %v)", list, err)
	}
	// UOW participation (ReadWrite commit, ReadOnly reject, rollback-only on error).
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	}, policyAuditScopeProv{})
	scopedCtx, _ := sreg.Bind(ctx, t1)
	_ = mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if err := st.SyncOriginRoles(txCtx, t1, alice, "oidc:uow", []string{"r-viewer"}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("SyncOriginRoles in ReadOnly UOW = %v", err)
		}
		return nil
	})
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		return st.SyncOriginRoles(txCtx, t1, alice, "oidc:uow", []string{"r-viewer"})
	}); err != nil {
		t.Fatalf("SyncOriginRoles in ReadWrite UOW = %v", err)
	}
	if uerr := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_ = st.SyncOriginRoles(txCtx, t1, alice, "oidc:uow", []string{"missing-role"})
		return nil
	}); !errors.Is(uerr, uow.ErrRollbackOnly) {
		t.Fatalf("SyncOriginRoles missing role in UOW = %v, want ErrRollbackOnly", uerr)
	}

	// P2-1: Diff-based SyncOriginRoles preserves original AssignedAt for unchanged roles!
	fk := clock.NewFake(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	st.Clock = fk
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:diff", []string{"r-admin", "r-editor"}); err != nil {
		t.Fatal(err)
	}
	before, err := st.ListRoleAssignments(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	var adminBefore time.Time
	for _, a := range before {
		if a.Origin == "oidc:diff" && a.RoleID == "r-admin" {
			adminBefore = a.AssignedAt
		}
	}
	if adminBefore.IsZero() {
		t.Fatal("missing initial AssignedAt for oidc:diff r-admin")
	}
	// Advance clock by 2 hours, keep r-admin, drop r-editor, add r-viewer.
	fk.Advance(2 * time.Hour)
	if err := st.SyncOriginRoles(ctx, t1, alice, "oidc:diff", []string{"r-admin", "r-viewer"}); err != nil {
		t.Fatal(err)
	}
	after, err := st.ListRoleAssignments(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	var adminAfter, viewerAfter time.Time
	var editorStillPresent bool
	for _, a := range after {
		if a.Origin != "oidc:diff" {
			continue
		}
		switch a.RoleID {
		case "r-admin":
			adminAfter = a.AssignedAt
		case "r-viewer":
			viewerAfter = a.AssignedAt
		case "r-editor":
			editorStillPresent = true
		}
	}
	if editorStillPresent {
		t.Fatal("removed role r-editor still present under oidc:diff")
	}
	if !adminAfter.Equal(adminBefore) {
		t.Fatalf("unchanged role r-admin AssignedAt mutated: before=%v after=%v", adminBefore, adminAfter)
	}
	if !viewerAfter.Equal(fk.Now()) {
		t.Fatalf("newly added role r-viewer AssignedAt = %v, want %v", viewerAfter, fk.Now())
	}
}

type policyAuditScopeProv struct{}

func (policyAuditScopeProv) Kinds() []string { return []string{"tenant"} }
func (policyAuditScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (policyAuditScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
