// Package main demonstrates multi-scope hierarchy (tenant -> org.enterprise ->
// org.organization with GovernanceOnly parent edges), *policy.GrantAuthorizer,
// dual-permission ResourcePolicy via application.AuthorizedCommandResult, and
// explicit User Deny overriding Role Allow — all against a real SQLite database.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var errNotFound = errors.New("NOT_FOUND")

type docRow struct {
	ID        string
	CreatorID string
	Title     string
	Version   int64
}

var docsMeta = database.MustEntityMeta[docRow](database.EntityConfig{
	Table:     "docs",
	OwnerMode: database.OwnerModeScopeAware,
})

var docsSchema = fstest.MapFS{
	"docs/5000001_docs.sql": &fstest.MapFile{
		Data: []byte(`-- +goose Up
CREATE TABLE docs (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  creator_id TEXT NOT NULL,
  title TEXT NOT NULL,
  version INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
SELECT 1;
`),
	},
}

type staticVerifier struct {
	principal scope.PrincipalRef
	tenant    string
}

func (v staticVerifier) Kind() string { return identity.BearerKind }

func (v staticVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: v.principal,
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

type multiScopeProvider struct {
	memberships map[scope.PrincipalRef]map[scope.ScopeRef]bool
	authz       *policy.GrantAuthorizer
}

func (p *multiScopeProvider) Kinds() []string {
	return []string{"tenant", "org.enterprise", "org.organization"}
}

func (p *multiScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if err := scope.Validate(ref); err != nil {
		return scope.ScopeBinding{}, err
	}
	if !p.memberships[principal][ref] {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         principal,
		AuthorityRevision: "rev-1",
	}, nil
}

func (p *multiScopeProvider) Authorize(ctx context.Context, _ scope.ScopeBinding, permission string) error {
	return p.authz.Authorize(ctx, permission)
}

func (p *multiScopeProvider) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	switch b.Ref.Kind {
	case "org.enterprise":
		return []scope.ParentLink{{
			Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID},
			EdgeMode: scope.GovernanceOnly,
		}}, nil
	case "org.organization":
		return []scope.ParentLink{{
			Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "org.enterprise", ID: "ent-1"},
			EdgeMode: scope.GovernanceOnly,
		}}, nil
	default:
		return nil, nil
	}
}

func loadDoc(ctx context.Context, id string) (docRow, error) {
	var d docRow
	err := docsMeta.Select("id", "creator_id", "title", "version").
		Where(func(w *database.WhereBuilder) { w.Eq("id", id) }).
		QueryRow(ctx, database.SQLiteDialect).
		Scan(&d.ID, &d.CreatorID, &d.Title, &d.Version)
	if database.IsNotFound(err) {
		return docRow{}, errNotFound
	}
	return d, err
}

func updateDoc(ctx context.Context, mgr uow.UnitOfWorkManager, authz policy.Authorizer, id, newTitle string) (docRow, error) {
	return application.AuthorizedCommandResult(
		ctx,
		mgr,
		authz,
		"docs.update",
		func(txCtx context.Context) error {
			binding, ok := scope.Current(txCtx)
			if !ok {
				return scope.ErrDenied
			}
			existing, err := loadDoc(txCtx, id)
			if err != nil {
				return err
			}
			// Dual-permission ResourcePolicy: creators may update with docs.update;
			// updating someone else's document requires docs.update.any.
			if existing.CreatorID != binding.Principal.ID {
				return policy.Require(txCtx, authz, "docs.update.any", nil)
			}
			return nil
		},
		func(txCtx context.Context) (docRow, error) {
			existing, err := loadDoc(txCtx, id)
			if err != nil {
				return docRow{}, err
			}
			q, args, err := docsMeta.BuildOptimisticUpdate(txCtx, database.SQLiteDialect, []database.ColumnValue{
				{Column: "title", Value: newTitle},
			}, existing.Version, func(w *database.WhereBuilder) { w.Eq("id", id) })
			if err != nil {
				return docRow{}, err
			}
			ex, err := database.Current(txCtx)
			if err != nil {
				return docRow{}, err
			}
			res, err := ex.Exec(txCtx, q, args...)
			if err != nil {
				return docRow{}, err
			}
			if res.RowsAffected != 1 {
				return docRow{}, database.ErrConflict
			}
			existing.Title = newTitle
			existing.Version++
			return existing, nil
		},
	)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	clk := clock.NewSentinelFake()

	tmpDir, err := os.MkdirTemp("", "pangolin-scoped-policy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	sqlRes, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(tmpDir, "demo.db"),
		MaxOpen: 4,
	})
	if err != nil {
		return err
	}
	defer sqlRes.Pool().Close()

	migRunner, err := migration.New(sqlRes.Pool(), database.SQLiteDialect, docsSchema, 5000001, 5000001)
	if err != nil {
		return err
	}
	if err := migRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "docs", Directory: "docs"}}); err != nil {
		return err
	}

	mgr, err := uow.NewManager(sqlRes, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		return err
	}

	permReg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "docs.read", Group: "docs", AllowedScopeKinds: []string{"org.organization"}})
		b.Add(policy.PermissionDefinition{Code: "docs.create", Group: "docs", AllowedScopeKinds: []string{"org.organization"}})
		b.Add(policy.PermissionDefinition{Code: "docs.update", Group: "docs", AllowedScopeKinds: []string{"org.organization"}})
		b.Add(policy.PermissionDefinition{Code: "docs.update.any", Group: "docs", AllowedScopeKinds: []string{"org.organization"}})
		b.Add(policy.PermissionDefinition{Code: "enterprise.admin", Group: "enterprise", AllowedScopeKinds: []string{"org.enterprise"}})
		return nil
	}))
	if err != nil {
		return err
	}
	grantStore := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	authz := &policy.GrantAuthorizer{Store: grantStore, Registry: permReg}

	ent1 := scope.ScopeRef{TenantID: "tenant-a", Kind: "org.enterprise", ID: "ent-1"}
	orgA := scope.ScopeRef{TenantID: "tenant-a", Kind: "org.organization", ID: "org-a"}
	orgB := scope.ScopeRef{TenantID: "tenant-a", Kind: "org.organization", ID: "org-b"}

	eve := scope.PrincipalRef{Kind: "user", ID: "eve"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	carol := scope.PrincipalRef{Kind: "user", ID: "carol"}
	dave := scope.PrincipalRef{Kind: "user", ID: "dave"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}

	prov := &multiScopeProvider{
		authz: authz,
		memberships: map[scope.PrincipalRef]map[scope.ScopeRef]bool{
			eve:   {ent1: true},
			alice: {orgA: true},
			carol: {orgA: true},
			dave:  {orgA: true},
			bob:   {orgB: true},
		},
	}

	rb, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		return err
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: prov}); err != nil {
		return err
	}
	if err := rb.RegisterKind(scope.KindRegistration{
		Kind:     "org.enterprise",
		Provider: prov,
		Parents:  []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
	}); err != nil {
		return err
	}
	if err := rb.RegisterKind(scope.KindRegistration{
		Kind:     "org.organization",
		Provider: prov,
		Parents:  []scope.ParentEdge{{ParentKind: "org.enterprise", Mode: scope.GovernanceOnly}},
	}); err != nil {
		return err
	}
	sreg, err := rb.Build()
	if err != nil {
		return err
	}
	authz.Ancestry = sreg

	grantUser := func(ref scope.ScopeRef, p scope.PrincipalRef, perm string, decision policy.Decision) error {
		return grantStore.SetGrant(ctx, policy.Grant{
			Scope:       ref,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(p),
			Permission:  perm,
			Decision:    decision,
		})
	}

	// Eve holds enterprise.admin on ent-1 only (GovernanceOnly parent never grants org content access).
	if err := grantUser(ent1, eve, "enterprise.admin", policy.Allow); err != nil {
		return err
	}
	// Alice and Carol have docs.read/create/update on org-a (not docs.update.any).
	for _, perm := range []string{"docs.read", "docs.create", "docs.update"} {
		if err := grantUser(orgA, alice, perm, policy.Allow); err != nil {
			return err
		}
		if err := grantUser(orgA, carol, perm, policy.Allow); err != nil {
			return err
		}
	}
	// Bob has docs.read/update on sibling org-b.
	for _, perm := range []string{"docs.read", "docs.update"} {
		if err := grantUser(orgB, bob, perm, policy.Allow); err != nil {
			return err
		}
	}
	// Dave gets role "editor" granting docs.update and docs.update.any on org-a.
	if _, err := grantStore.CreateRole(ctx, policy.Role{Scope: orgA, ID: "editor", Name: "Editor"}); err != nil {
		return err
	}
	for _, perm := range []string{"docs.update", "docs.update.any"} {
		if err := grantStore.SetGrant(ctx, policy.Grant{
			Scope:       orgA,
			Provider:    policy.ProviderRole,
			ProviderKey: "editor",
			Permission:  perm,
			Decision:    policy.Allow,
		}); err != nil {
			return err
		}
	}
	if err := grantStore.AssignRole(ctx, policy.RoleAssignment{Scope: orgA, Principal: dave, RoleID: "editor"}); err != nil {
		return err
	}

	authAs := func(p scope.PrincipalRef) (context.Context, error) {
		pipe, pErr := identity.NewPipeline(staticVerifier{principal: p, tenant: "tenant-a"})
		if pErr != nil {
			return nil, pErr
		}
		return pipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.BearerKind, Value: "tok-" + p.ID})
	}
	bindAs := func(p scope.PrincipalRef, ref scope.ScopeRef) (context.Context, error) {
		authCtx, aErr := authAs(p)
		if aErr != nil {
			return nil, aErr
		}
		return sreg.Bind(authCtx, ref)
	}

	// 1. Enterprise governance role cannot access org-a or perform org-level docs.update.
	eveAuthCtx, err := authAs(eve)
	if err != nil {
		return err
	}
	_, eveBindOrgErr := sreg.Bind(eveAuthCtx, orgA)
	eveEntCtx, err := sreg.Bind(eveAuthCtx, ent1)
	if err != nil {
		return err
	}
	eveDocErr := authz.Authorize(eveEntCtx, "docs.update")
	enterpriseDenied := errors.Is(eveBindOrgErr, scope.ErrDenied) && errors.Is(eveDocErr, scope.ErrDenied)

	// Alice creates D-1 inside org-a.
	aliceCtx, err := bindAs(alice, orgA)
	if err != nil {
		return err
	}
	if err := application.AuthorizedCommand(aliceCtx, mgr, authz, "docs.create", nil, func(txCtx context.Context) error {
		q, args, buildErr := docsMeta.BuildInsert(txCtx, database.SQLiteDialect, []database.ColumnValue{
			{Column: "id", Value: "D-1"},
			{Column: "creator_id", Value: alice.ID},
			{Column: "title", Value: "Original"},
			{Column: "version", Value: int64(1)},
		})
		if buildErr != nil {
			return buildErr
		}
		ex, curErr := database.Current(txCtx)
		if curErr != nil {
			return curErr
		}
		_, execErr := ex.Exec(txCtx, q, args...)
		return execErr
	}); err != nil {
		return err
	}

	// 2. Sibling org-b is strictly isolated from org-a rows.
	bobCtx, err := bindAs(bob, orgB)
	if err != nil {
		return err
	}
	_, bobReadErr := application.AuthorizedQueryResult(bobCtx, mgr, authz, "docs.read", nil, func(txCtx context.Context) (docRow, error) {
		return loadDoc(txCtx, "D-1")
	})
	_, bobUpdateErr := updateDoc(bobCtx, mgr, authz, "D-1", "Cross-org edit")
	siblingIsolated := errors.Is(bobReadErr, errNotFound) && errors.Is(bobUpdateErr, errNotFound)

	// 3. Creator Alice updates her own doc with only docs.update.
	_, aliceUpdateErr := updateDoc(aliceCtx, mgr, authz, "D-1", "Alice edit")
	creatorAllowed := aliceUpdateErr == nil

	// 4. Peer Carol in org-a lacks docs.update.any and is denied updating Alice's doc.
	carolCtx, err := bindAs(carol, orgA)
	if err != nil {
		return err
	}
	_, carolUpdateErr := updateDoc(carolCtx, mgr, authz, "D-1", "Carol edit")
	peerDenied := errors.Is(carolUpdateErr, scope.ErrDenied)

	// 5. Dave has editor role granting docs.update.any and may update Alice's doc.
	daveCtx, err := bindAs(dave, orgA)
	if err != nil {
		return err
	}
	_, daveUpdateErr := updateDoc(daveCtx, mgr, authz, "D-1", "Dave edit")
	privilegedAllowed := daveUpdateErr == nil

	// 6. Explicit User Deny on docs.update.any overrides Dave's Role Allow.
	if err := grantUser(orgA, dave, "docs.update.any", policy.Deny); err != nil {
		return err
	}
	_, daveDeniedErr := updateDoc(daveCtx, mgr, authz, "D-1", "Dave edit after deny")
	userDenyOverrides := errors.Is(daveDeniedErr, scope.ErrDenied)

	fmt.Printf("enterprise_governance_denied_org_content=%v\n", enterpriseDenied)
	fmt.Printf("sibling_org_isolated=%v\n", siblingIsolated)
	fmt.Printf("creator_update_allowed=%v\n", creatorAllowed)
	fmt.Printf("peer_without_update_any_denied=%v\n", peerDenied)
	fmt.Printf("privileged_with_update_any_allowed=%v\n", privilegedAllowed)
	fmt.Printf("user_deny_overrides_role=%v\n", userDenyOverrides)
	return nil
}
