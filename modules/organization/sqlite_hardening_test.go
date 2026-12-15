package organization

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type sqliteOrgFixture struct {
	t         *testing.T
	db        *sql.DB
	res       *sqlite.Resource
	mgr       uow.UnitOfWorkManager
	store     *Store
	registry  *scope.Registry
	tenantRes *tenancy.Resolver
	tenant    string
	inUse     bool
	inUseErr  error
	effects   []Change
	effectErr error
	denyPerm  map[string]bool
	idVar     *ambient.Var[scope.PrincipalRef]
}

func newSQLiteOrgFixture(t *testing.T, tenant string) *sqliteOrgFixture {
	t.Helper()
	return sqliteOrgFixtureWithReader(t, tenant, false)
}

func sqliteOrgFixtureWithReader(t *testing.T, tenant string, dedicated bool) *sqliteOrgFixture {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "org.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	maxOpen := 4
	if dedicated {
		t.Chdir(t.TempDir())
		dbPath = "file:org.db?_pragma=journal_mode(WAL)&_txlock=immediate"
		maxOpen = 1
	}
	res, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: maxOpen})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	dialect := res.Dialect()
	sources := migration.JoinFS(map[string]fs.FS{
		"tenant":       tenancydb.MigrationsFor(dialect.Engine),
		"scope":        migration.ScopeMigrationsFor(dialect.Engine),
		"organization": MigrationsFor(dialect.Engine),
		"idempotency":  idempotency.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(res.Pool(), dialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "scope", DependsOn: []string{"tenant"}, Directory: "scope"},
		{Module: "organization", DependsOn: []string{"scope"}, Directory: "organization"},
		{Module: "idempotency", DependsOn: []string{"organization"}, Directory: "idempotency"},
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("Apply migrations: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}

	f := &sqliteOrgFixture{
		t:        t,
		db:       res.Pool(),
		res:      res,
		mgr:      mgr,
		tenant:   tenant,
		denyPerm: map[string]bool{},
		idVar:    ambient.New[scope.PrincipalRef](),
	}

	// Seed tenant row in neutral resource_scopes catalog.
	if _, err := f.db.ExecContext(ctx,
		`INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES (?, 'tenant', ?, 'active', 1)`,
		tenant, tenant,
	); err != nil {
		t.Fatalf("seed tenant catalog: %v", err)
	}

	tenantAuth := tenancydb.Authority{DB: f.db, Dialect: dialect}
	tr, err := tenancy.NewResolver(func(c context.Context) (scope.PrincipalRef, string, bool) {
		p, ok := f.idVar.Current(c)
		if !ok {
			return scope.PrincipalRef{}, "", false
		}
		return p, tenant, true
	}, tenantAuth)
	if err != nil {
		t.Fatalf("tenancy.NewResolver: %v", err)
	}
	f.tenantRes = tr

	idem, err := idempotency.New(idempotency.Config{
		Dialect:      dialect,
		MaxKeyBytes:  128,
		MaxBodyBytes: 1 << 20,
		RetryWindow:  time.Hour,
		Retention:    24 * time.Hour,
		Protect:      func(b []byte) ([]byte, error) { return b, nil },
		Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
	}, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("idempotency.NewWithDialect: %v", err)
	}

	reader := f.db
	if dedicated {
		reader, err = sql.Open("sqlite", "file:org.db?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reader.Close() })
		reader.SetMaxOpenConns(1)
	}
	store, err := NewStore(StoreOptions{
		AuthorityDB: reader,
		Dialect:     dialect,
		Manager:     mgr,
		Identity:    tenancy.Identity,
		Tenants:     tenantAuth,
		Permissions: PermissionFunc(func(_ context.Context, s Snapshot, action string) error {
			if f.denyPerm[action] {
				return scope.ErrDenied
			}
			if s.Role == "tenant" || s.Role == "owner" || (s.Role == "member" && action == "books.read") || (s.Role == "manager" && action == "enterprise.organizations.list") || (s.Role == "worker" && action == "events.project") {
				return nil
			}
			return scope.ErrDenied
		}),
		Effects: EffectsFunc(func(_ context.Context, ch Change) error {
			if f.effectErr != nil {
				return f.effectErr
			}
			f.effects = append(f.effects, ch)
			return nil
		}),
		UseChecker: UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) {
			return f.inUse, f.inUseErr
		}),
		Idempotency: idem,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	f.store = store

	provider, err := NewProvider(store)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	reg, err := scope.NewRegistry(
		tenancy.Identity,
		tenancy.Provider{Authority: tenantAuth, Permission: func(context.Context, scope.ScopeBinding, string) error { return nil }},
		provider,
	)
	if err != nil {
		t.Fatalf("scope.NewRegistry: %v", err)
	}
	f.registry = reg
	return f
}

func TestSQLiteImmediateWriterDedicatedReader(t *testing.T) {
	f := sqliteOrgFixtureWithReader(t, "single", true)
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	ctx := f.tenantCtx(alice)
	org, err := f.store.CreateOrganization(ctx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "single", IdempotencyKey: "create"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.options.AuthorityDB.Exec("UPDATE pangolin_resource_scopes SET version=2"); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("expected read-only SQLite: %v", err)
	}
	if _, err = f.store.SetOrganizationMembership(ctx, contracts.SetMembership{Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "add"}, Principal: bob, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CheckMembership(ctx, bob, org.Ref); err != nil {
		t.Fatal(err)
	}
	if err = f.store.RemoveOrganizationMembership(ctx, contracts.RemoveMembership{Command: contracts.Command{Target: org.Ref, ExpectedVersion: 2, IdempotencyKey: "remove"}, Principal: bob}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CheckMembership(ctx, bob, org.Ref); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("revoked: %v", err)
	}
}

func (f *sqliteOrgFixture) seedTenantMember(p scope.PrincipalRef) {
	f.t.Helper()
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT OR REPLACE INTO pangolin_security_tenant_memberships(tenant_id, principal_kind, principal_id, state, revision) VALUES (?, ?, ?, 'active', 1)`,
		f.tenant, p.Kind, p.ID,
	); err != nil {
		f.t.Fatalf("seedTenantMember(%+v): %v", p, err)
	}
}

func (f *sqliteOrgFixture) tenantCtx(p scope.PrincipalRef) context.Context {
	f.t.Helper()
	ctx := f.idVar.With(context.Background(), p)
	tctx, err := f.tenantRes.Resolve(ctx, "", "")
	if err != nil {
		f.t.Fatalf("Resolve(%+v): %v", p, err)
	}
	bound, err := f.registry.Bind(tctx, scope.ScopeRef{TenantID: f.tenant, Kind: "tenant", ID: f.tenant})
	if err != nil {
		f.t.Fatalf("Bind tenant(%+v): %v", p, err)
	}
	return bound
}

func (f *sqliteOrgFixture) scopeState(ref scope.ScopeRef) (string, int64) {
	f.t.Helper()
	var state string
	var ver int64
	if err := f.db.QueryRowContext(context.Background(),
		`SELECT state, version FROM pangolin_resource_scopes WHERE tenant_id=? AND scope_kind=? AND scope_id=?`,
		ref.TenantID, ref.Kind, ref.ID,
	).Scan(&state, &ver); err != nil {
		f.t.Fatalf("scopeState(%+v): %v", ref, err)
	}
	return state, ver
}

func (f *sqliteOrgFixture) orgRowState(id string) (string, int64) {
	f.t.Helper()
	var state string
	var ver int64
	if err := f.db.QueryRowContext(context.Background(),
		`SELECT state, version FROM pangolin_organization_organizations WHERE tenant_id=? AND id=?`,
		f.tenant, id,
	).Scan(&state, &ver); err != nil {
		f.t.Fatalf("orgRowState(%q): %v", id, err)
	}
	return state, ver
}

func (f *sqliteOrgFixture) entRowState(id string) (string, int64) {
	f.t.Helper()
	var state string
	var ver int64
	if err := f.db.QueryRowContext(context.Background(),
		`SELECT state, version FROM pangolin_organization_enterprises WHERE tenant_id=? AND id=?`,
		f.tenant, id,
	).Scan(&state, &ver); err != nil {
		f.t.Fatalf("entRowState(%q): %v", id, err)
	}
	return state, ver
}

func TestSQLiteOwnerlessTriggerPersistenceAndResumeGuard(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-trig")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	recoverer := scope.PrincipalRef{Kind: "user", ID: "recoverer"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	f.seedTenantMember(recoverer)

	aliceCtx := f.tenantCtx(alice)
	recCtx := f.tenantCtx(recoverer)

	// 1. Sole-owner enterprise + org + dual-owner org + archived org.
	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-1", IdempotencyKey: "k-ent-1"})
	if err != nil {
		t.Fatalf("CreateEnterprise: %v", err)
	}
	soleOrg, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-sole", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-sole"})
	if err != nil {
		t.Fatalf("CreateOrganization sole: %v", err)
	}
	dualOrg, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-dual", IdempotencyKey: "k-dual"})
	if err != nil {
		t.Fatalf("CreateOrganization dual: %v", err)
	}
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command:   contracts.Command{Target: dualOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-dual-bob"},
		Principal: bob,
		Role:      "owner",
	}); err != nil {
		t.Fatalf("add bob owner: %v", err)
	}
	archOrg, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-arch", IdempotencyKey: "k-arch"})
	if err != nil {
		t.Fatalf("CreateOrganization arch: %v", err)
	}
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: archOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-arch-do"}); err != nil {
		t.Fatalf("Archive: %v", err)
	}

	// 2. Revoke Alice's tenant membership -> SQLite 4800017 trigger runs!
	if _, err := f.db.ExecContext(context.Background(),
		`UPDATE pangolin_security_tenant_memberships SET state='revoked', revision=revision+1 WHERE tenant_id=? AND principal_kind='user' AND principal_id='alice'`,
		f.tenant,
	); err != nil {
		t.Fatalf("revoke alice tenant membership: %v", err)
	}

	// Sole-owner org & enterprise MUST transition to persistent 'ownerless' and increment version!
	if st, ver := f.scopeState(soleOrg.Ref); st != "ownerless" || ver != 2 {
		t.Fatalf("soleOrg catalog = (%q, %d), want (ownerless, 2)", st, ver)
	}
	if st, ver := f.orgRowState(soleOrg.Ref.ID); st != "ownerless" || ver != 2 {
		t.Fatalf("soleOrg row = (%q, %d), want (ownerless, 2)", st, ver)
	}
	if st, ver := f.scopeState(ent.Ref); st != "ownerless" || ver != 2 {
		t.Fatalf("ent catalog = (%q, %d), want (ownerless, 2)", st, ver)
	}
	if st, ver := f.entRowState(ent.Ref.ID); st != "ownerless" || ver != 2 {
		t.Fatalf("ent row = (%q, %d), want (ownerless, 2)", st, ver)
	}
	// Dual-owner org stays 'active' (bob is still an active qualified owner) while version increments!
	if st, ver := f.scopeState(dualOrg.Ref); st != "active" || ver != 3 {
		t.Fatalf("dualOrg catalog = (%q, %d), want (active, 3)", st, ver)
	}
	// Archived org stays 'archived' (never downgraded to ownerless)!
	if st, _ := f.scopeState(archOrg.Ref); st != "archived" {
		t.Fatalf("archOrg catalog = %q, want archived", st)
	}

	// 3. Reinstating Alice's tenant membership MUST NOT undo 'ownerless' (persistence invariant!).
	if _, err := f.db.ExecContext(context.Background(),
		`UPDATE pangolin_security_tenant_memberships SET state='active', revision=revision+1 WHERE tenant_id=? AND principal_kind='user' AND principal_id='alice'`,
		f.tenant,
	); err != nil {
		t.Fatalf("reinstate alice: %v", err)
	}
	if st, _ := f.scopeState(soleOrg.Ref); st != "ownerless" {
		t.Fatalf("reinstatement must not clear ownerless, got %q", st)
	}
	aliceCtx = f.tenantCtx(alice)
	if _, err := f.registry.Bind(aliceCtx, soleOrg.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ownerless org Bind must fail, got %v", err)
	}
	// Resume on ownerless scope fails with ErrConflict!
	if err := f.store.Resume(recCtx, contracts.Command{Target: soleOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-res-ownerless"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Resume on ownerless must fail with ErrConflict, got %v", err)
	}

	// 4. Audited Recover restores enterprise and soleOrg to active with recoverer as owner!
	if err := f.store.Recover(recCtx, contracts.Command{Target: ent.Ref, ExpectedVersion: 2, IdempotencyKey: "k-rec-ent"}, recoverer); err != nil {
		t.Fatalf("Recover ent: %v", err)
	}
	if err := f.store.Recover(recCtx, contracts.Command{Target: soleOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-rec-org"}, recoverer); err != nil {
		t.Fatalf("Recover soleOrg: %v", err)
	}
	if _, err := f.registry.Bind(recCtx, soleOrg.Ref); err != nil {
		t.Fatalf("Bind after Recover: %v", err)
	}

	// 5. Resume owner-count guard: even if a suspended scope somehow has 0 active owners in DB, Resume MUST reject with ErrConflict!
	suspOrg, err := f.store.CreateOrganization(recCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-susp-no-own", IdempotencyKey: "k-susp-own"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Suspend(recCtx, contracts.Command{Target: suspOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-susp-do"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`UPDATE pangolin_organization_owners SET state='revoked' WHERE tenant_id=? AND scope_kind=? AND scope_id=?`,
		f.tenant, suspOrg.Ref.Kind, suspOrg.Ref.ID,
	); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Resume(recCtx, contracts.Command{Target: suspOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-res-no-owner"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Resume with 0 qualified owners must fail with ErrConflict, got %v", err)
	}
}

func TestSQLiteFullGovernanceLifecycleAndSecurityHardening(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-gov")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	svc := scope.PrincipalRef{Kind: "service", ID: "worker-1"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	f.seedTenantMember(svc)

	aliceCtx := f.tenantCtx(alice)
	bobCtx := f.tenantCtx(bob)
	svcCtx := f.tenantCtx(svc)

	// 1. Service principal restrictions on CreateEnterprise / CreateOrganization / SetMembership / SetEnterpriseRole / Recover / owner() / JoinAsOwner.
	if _, err := f.store.CreateEnterprise(svcCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "svc-ent", IdempotencyKey: "k-svc-ent"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service CreateEnterprise must fail with ErrDenied, got %v", err)
	}
	if _, err := f.store.CreateOrganization(svcCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "svc-org", IdempotencyKey: "k-svc-org"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service CreateOrganization must fail with ErrDenied, got %v", err)
	}

	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-main", IdempotencyKey: "k-e1"})
	if err != nil {
		t.Fatalf("CreateEnterprise: %v", err)
	}
	ent2, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-two", IdempotencyKey: "k-e2"})
	if err != nil {
		t.Fatalf("CreateEnterprise 2: %v", err)
	}
	org, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-main", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-o1"})
	if err != nil {
		t.Fatalf("CreateOrganization under ent: %v", err)
	}
	org2, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-standalone", IdempotencyKey: "k-o2"})
	if err != nil {
		t.Fatalf("CreateOrganization standalone: %v", err)
	}

	// Reject service principals in memberships, enterprise roles, recovery, and owner().
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-svc-mem"}, Principal: svc, Role: "member",
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("SetOrganizationMembership(service) = %v, want ErrInvalid", err)
	}
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-svc-rm"}, Principal: svc,
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("RemoveOrganizationMembership(service) = %v, want ErrInvalid", err)
	}
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-svc-er"}, Principal: svc, Role: "manager",
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("SetEnterpriseRole(service) = %v, want ErrInvalid", err)
	}
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-svc-rec"}, svc); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("Recover(service) = %v, want ErrInvalid", err)
	}
	if err := owner(aliceCtx, org.Ref, svc, true); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("owner(service) = %v, want ErrInvalid", err)
	}
	if _, err := upsertRole(aliceCtx, orgExecutor{dialect: dbport.SQLiteDialect}, "organization_memberships", "organization_id", f.tenant, org.Ref.ID, svc, "member"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("upsertRole(service) = %v, want ErrInvalid", err)
	}

	// 2. Membership, last-owner protection, enterprise roles, JoinAsOwner, Transfer, pagination.
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-last-down"}, Principal: alice, Role: "member",
	}); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last owner downgrade: %v", err)
	}
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-last-rm"}, Principal: alice,
	}); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last owner remove: %v", err)
	}
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-add-bob-1"}, Principal: bob, Role: "member",
	}); err != nil {
		t.Fatalf("add bob member: %v", err)
	}
	// Promote bob to owner (tests upsertRole ON CONFLICT DO UPDATE!) -> version bumps to 2!
	mem2, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 2, IdempotencyKey: "k-add-bob-2"}, Principal: bob, Role: "owner",
	})
	if err != nil || mem2.Version != 2 || mem2.Role != "owner" {
		t.Fatalf("promote bob owner: %+v err=%v", mem2, err)
	}
	// Remove alice from org (bob remains owner), then alice uses JoinAsOwner as enterprise owner!
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 3, IdempotencyKey: "k-rm-alice"}, Principal: alice,
	}); err != nil {
		t.Fatalf("remove alice: %v", err)
	}
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 4, IdempotencyKey: "k-join-alice"}); err != nil {
		t.Fatalf("JoinAsOwner: %v", err)
	}
	// Standalone org JoinAsOwner fails with ErrDenied.
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: org2.Ref, ExpectedVersion: 1, IdempotencyKey: "k-join-standalone"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("JoinAsOwner standalone: %v", err)
	}
	// SetEnterpriseRole for bob as manager, then promote to owner.
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-er-bob-1"}, Principal: bob, Role: "manager",
	}); err != nil {
		t.Fatalf("SetEnterpriseRole manager: %v", err)
	}
	// Non-owner enterprise manager cannot JoinAsOwner!
	if err := f.store.JoinAsOwner(bobCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 5, IdempotencyKey: "k-join-bob-mgr"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("JoinAsOwner as manager: %v", err)
	}
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 2, IdempotencyKey: "k-er-bob-2"}, Principal: bob, Role: "owner",
	}); err != nil {
		t.Fatalf("SetEnterpriseRole owner: %v", err)
	}

	// ListMyOrganizations + ListEnterpriseOrganizations cursor pagination.
	myPage1, err := f.store.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 1})
	if err != nil || len(myPage1.Items) != 1 || myPage1.NextCursor == "" {
		t.Fatalf("ListMyOrganizations p1: %+v err=%v", myPage1, err)
	}
	myPage2, err := f.store.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 1, Cursor: myPage1.NextCursor})
	if err != nil || len(myPage2.Items) != 1 || myPage2.Items[0].Ref == myPage1.Items[0].Ref {
		t.Fatalf("ListMyOrganizations p2: %+v err=%v", myPage2, err)
	}

	// Transfer org from ent to ent2.
	moved, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 5, IdempotencyKey: "k-xfer-1"}, EnterpriseID: &ent2.Ref.ID,
	})
	if err != nil || moved.EnterpriseID == nil || *moved.EnterpriseID != ent2.Ref.ID || moved.Version != 6 {
		t.Fatalf("AssignEnterprise: %+v err=%v", moved, err)
	}
	entOrgs, err := f.store.ListEnterpriseOrganizations(aliceCtx, ent2.Ref, contracts.PageRequest{Limit: 10})
	if err != nil || len(entOrgs.Items) != 1 || entOrgs.Items[0].Ref != org.Ref {
		t.Fatalf("ListEnterpriseOrganizations: %+v err=%v", entOrgs, err)
	}
	// Non-empty enterprise archive rejected with ErrInUse.
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: ent2.Ref, ExpectedVersion: 1, IdempotencyKey: "k-arch-nonempty"}); !errors.Is(err, ErrInUse) {
		t.Fatalf("Archive non-empty enterprise: %v", err)
	}
	// In-use org archive rejected with ErrInUse.
	f.inUse = true
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 6, IdempotencyKey: "k-arch-inuse"}); !errors.Is(err, ErrInUse) {
		t.Fatalf("Archive in-use org: %v", err)
	}
	f.inUse = false

	// 3. Store.Authorize and Store.Parent hardening!
	boundOrgCtx, err := f.registry.Bind(aliceCtx, org.Ref)
	if err != nil {
		t.Fatalf("Bind org: %v", err)
	}
	orgBinding, _ := scope.Current(boundOrgCtx)

	// Valid non-UOW Authorize & Parent succeed.
	if err := f.store.Authorize(boundOrgCtx, orgBinding, "books.write"); err != nil {
		t.Fatalf("Authorize valid: %v", err)
	}
	parentRef, hasParent, err := f.store.Parent(boundOrgCtx, orgBinding)
	if err != nil || !hasParent || parentRef != ent2.Ref {
		t.Fatalf("Parent valid: (%+v, %v, %v)", parentRef, hasParent, err)
	}
	// Standalone org Parent returns (zero, false, nil).
	boundStandalone, err := f.registry.Bind(aliceCtx, org2.Ref)
	if err != nil {
		t.Fatal(err)
	}
	standaloneBinding, _ := scope.Current(boundStandalone)
	if _, has, err := f.store.Parent(boundStandalone, standaloneBinding); err != nil || has {
		t.Fatalf("standalone Parent: has=%v err=%v", has, err)
	}

	// Unbound / mismatched context MUST fail closed in Authorize & Parent!
	if err := f.store.Authorize(aliceCtx, orgBinding, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorize with mismatched tenant ctx must fail with ErrDenied, got %v", err)
	}
	if _, _, err := f.store.Parent(aliceCtx, orgBinding); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Parent with mismatched ctx must fail with ErrDenied, got %v", err)
	}

	// Inside active UOW: admitted snapshot succeeds; AFTER UOW ends: endedCtx MUST fail closed with uow.ErrEnded!
	var endedOrgCtx context.Context
	var admittedOrgBinding scope.ScopeBinding
	if err := f.mgr.Within(boundOrgCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		endedOrgCtx = uctx
		admittedOrgBinding, _ = scope.Current(uctx)
		if err := f.store.Authorize(uctx, admittedOrgBinding, "books.write"); err != nil {
			return err
		}
		pRef, ok, err := f.store.Parent(uctx, admittedOrgBinding)
		if err != nil || !ok || pRef != ent2.Ref {
			return fmt.Errorf("Parent in UOW: %+v %v %v", pRef, ok, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Within org UOW: %v", err)
	}
	if err := f.store.Authorize(endedOrgCtx, admittedOrgBinding, "books.write"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Authorize on ended UOW must fail with uow.ErrClosed, got %v", err)
	}
	if _, _, err := f.store.Parent(endedOrgCtx, admittedOrgBinding); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Parent on ended UOW must fail with uow.ErrClosed, got %v", err)
	}

	// Stale non-UOW binding (org version bumped via restriction / transfer after Bind) MUST be rejected!
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_restrictions(tenant_id, scope_kind, scope_id, action) VALUES (?, ?, ?, 'books.delete')`,
		f.tenant, org.Ref.Kind, org.Ref.ID,
	); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Authorize(boundOrgCtx, orgBinding, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("stale non-UOW binding after restriction must fail with ErrDenied, got %v", err)
	}
	if _, _, err := f.store.Parent(boundOrgCtx, orgBinding); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("stale non-UOW Parent binding must fail with ErrDenied, got %v", err)
	}
	// Fresh bind observes restriction and denies 'books.delete' while allowing 'books.write'.
	freshOrgCtx, err := f.registry.Bind(aliceCtx, org.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.registry.Authorize(freshOrgCtx, "books.delete"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("restricted action must be denied, got %v", err)
	}
	if err := f.registry.Authorize(freshOrgCtx, "books.write"); err != nil {
		t.Fatalf("unrestricted action failed: %v", err)
	}

	// 4. Idempotency replay on Suspend and Archive!
	suspCmd := contracts.Command{Target: org2.Ref, ExpectedVersion: 1, IdempotencyKey: "k-replay-susp"}
	if err := f.store.Suspend(aliceCtx, suspCmd); err != nil {
		t.Fatalf("Suspend initial: %v", err)
	}
	if st, ver := f.scopeState(org2.Ref); st != "suspended" || ver != 2 {
		t.Fatalf("after Suspend: (%q, %d)", st, ver)
	}
	// Replaying the EXACT same Suspend command succeeds and does NOT bump version again!
	if err := f.store.Suspend(aliceCtx, suspCmd); err != nil {
		t.Fatalf("Suspend idempotent replay failed: %v", err)
	}
	if st, ver := f.scopeState(org2.Ref); st != "suspended" || ver != 2 {
		t.Fatalf("after Suspend replay: (%q, %d), want (suspended, 2)", st, ver)
	}
	// Brand-new Suspend key on already-suspended org fails!
	if err := f.store.Suspend(aliceCtx, contracts.Command{Target: org2.Ref, ExpectedVersion: 2, IdempotencyKey: "k-new-susp"}); err == nil {
		t.Fatal("new Suspend on already-suspended org must fail")
	}
	// Revoked caller cannot replay Suspend!
	f.denyPerm["scope.suspended"] = true
	if err := f.store.Suspend(aliceCtx, suspCmd); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unauthorized Suspend replay must fail closed, got %v", err)
	}
	delete(f.denyPerm, "scope.suspended")

	// Resume, then Archive + idempotent Archive replay!
	if err := f.store.Resume(aliceCtx, contracts.Command{Target: org2.Ref, ExpectedVersion: 2, IdempotencyKey: "k-res-org2"}); err != nil {
		t.Fatalf("Resume org2: %v", err)
	}
	archCmd := contracts.Command{Target: org2.Ref, ExpectedVersion: 3, IdempotencyKey: "k-replay-arch"}
	if err := f.store.Archive(aliceCtx, archCmd); err != nil {
		t.Fatalf("Archive initial: %v", err)
	}
	if err := f.store.Archive(aliceCtx, archCmd); err != nil {
		t.Fatalf("Archive idempotent replay failed: %v", err)
	}
	if st, ver := f.scopeState(org2.Ref); st != "archived" || ver != 4 {
		t.Fatalf("after Archive replay: (%q, %d), want (archived, 4)", st, ver)
	}
	// Brand-new Archive key on already-archived org fails!
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: org2.Ref, ExpectedVersion: 4, IdempotencyKey: "k-new-arch"}); err == nil {
		t.Fatal("new Archive on already-archived org must fail")
	}

	// 5. CreateOrganization under suspended enterprise fails!
	if err := f.store.Suspend(aliceCtx, contracts.Command{Target: ent.Ref, ExpectedVersion: 3, IdempotencyKey: "k-susp-ent1"}); err != nil {
		t.Fatalf("Suspend ent1: %v", err)
	}
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{
		TenantID: f.tenant, Slug: "org-under-susp", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-o-susp-parent",
	}); err == nil {
		t.Fatal("CreateOrganization under suspended enterprise must fail")
	}

	// 6. Export -> EncodeBundle -> DecodeBundle -> Import (fresh SQLite DB) -> Reconcile + completeness checks!
	// Also seed a service grant so Export/Import exercises Grants too.
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_scope_grants(tenant_id, scope_kind, scope_id, principal_kind, principal_id, role) VALUES (?, ?, ?, 'service', 'worker-1', 'worker')`,
		f.tenant, org.Ref.Kind, org.Ref.ID,
	); err != nil {
		t.Fatal(err)
	}
	// Verify service principal can bind & authorize org via scope_grant!
	svcOrgCtx, err := f.registry.Bind(svcCtx, org.Ref)
	if err != nil {
		t.Fatalf("service Bind org: %v", err)
	}
	if err := f.registry.Authorize(svcOrgCtx, "events.project"); err != nil {
		t.Fatalf("service Authorize events.project: %v", err)
	}

	exported, err := f.store.Export(aliceCtx)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	encoded, err := EncodeBundle(exported)
	if err != nil {
		t.Fatalf("EncodeBundle: %v", err)
	}
	decoded, err := DecodeBundle(encoded)
	if err != nil {
		t.Fatalf("DecodeBundle: %v", err)
	}

	// Import into a second fresh SQLite DB and Reconcile!
	f2 := newSQLiteOrgFixture(t, f.tenant)
	f2.seedTenantMember(alice)
	f2.seedTenantMember(bob)
	f2.seedTenantMember(svc)
	aliceCtx2 := f2.tenantCtx(alice)
	if err := f2.store.Import(aliceCtx2, decoded); err != nil {
		t.Fatalf("Import into fresh DB: %v", err)
	}
	reExported, err := f2.store.Export(aliceCtx2)
	if err != nil {
		t.Fatalf("Export after Import: %v", err)
	}
	if err := Reconcile(exported, reExported); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	// Non-empty target schema rejected with ErrConflict!
	if err := f2.store.Import(aliceCtx2, decoded); !errors.Is(err, ErrConflict) {
		t.Fatalf("second Import into non-empty DB: expected ErrConflict, got %v", err)
	}

	// Completeness check 1: residual restriction row (even with 0 enterprises/orgs) fails Import with ErrConflict!
	f3 := newSQLiteOrgFixture(t, f.tenant)
	f3.seedTenantMember(alice)
	f3.seedTenantMember(bob)
	f3.seedTenantMember(svc)
	if _, err := f3.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_restrictions(tenant_id, scope_kind, scope_id, action) VALUES (?, 'tenant', ?, 'books.delete')`,
		f.tenant, f.tenant,
	); err != nil {
		t.Fatal(err)
	}
	if err := f3.store.Import(f3.tenantCtx(alice), decoded); !errors.Is(err, ErrConflict) {
		t.Fatalf("Import with leftover restrictions must fail with ErrConflict, got %v", err)
	}

	// Completeness check 2: extra pre-existing org scope in pangolin_resource_scopes missing from bundle fails Import with ErrConflict!
	f4 := newSQLiteOrgFixture(t, f.tenant)
	f4.seedTenantMember(alice)
	f4.seedTenantMember(bob)
	f4.seedTenantMember(svc)
	if _, err := f4.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES (?, 'org.organization', '99999999-9999-4999-8999-999999999999', 'active', 1)`,
		f.tenant,
	); err != nil {
		t.Fatal(err)
	}
	if err := f4.store.Import(f4.tenantCtx(alice), decoded); !errors.Is(err, ErrConflict) {
		t.Fatalf("Import with truncated catalog missing existing scope must fail with ErrConflict, got %v", err)
	}
}

func TestStrengthenedBundleValidationAndModuleWithTenantProvider(t *testing.T) {
	id1 := "11111111-1111-4111-8111-111111111111"
	id2 := "22222222-2222-4222-8222-222222222222"
	entID := "33333333-3333-4333-8333-333333333333"
	entID2 := "44444444-4444-4444-8444-444444444444"
	ref1 := scope.ScopeRef{TenantID: "t", Kind: contracts.OrganizationKind, ID: id1}
	ref2 := scope.ScopeRef{TenantID: "t", Kind: contracts.OrganizationKind, ID: id2}
	entRef1 := scope.ScopeRef{TenantID: "t", Kind: contracts.EnterpriseKind, ID: entID}
	entRef2 := scope.ScopeRef{TenantID: "t", Kind: contracts.EnterpriseKind, ID: entID2}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	svc := scope.PrincipalRef{Kind: "service", ID: "bot"}

	// Duplicate org slugs rejected.
	dupOrgSlug := Bundle{
		Version: 1,
		Catalog: []CatalogRecord{{Ref: ref1, State: "active", Version: 1}, {Ref: ref2, State: "active", Version: 1}},
		Organizations: []contracts.Organization{
			{Ref: ref1, Slug: "same-slug", State: "active", Version: 1},
			{Ref: ref2, Slug: "same-slug", State: "active", Version: 1},
		},
		Memberships: []contracts.Membership{
			{TenantID: "t", OrganizationID: id1, Principal: alice, Role: "owner", State: "active", Version: 1},
			{TenantID: "t", OrganizationID: id2, Principal: alice, Role: "owner", State: "active", Version: 1},
		},
		Owners: []OwnerRecord{{Ref: ref1, Principal: alice, State: "active"}, {Ref: ref2, Principal: alice, State: "active"}},
	}
	if err := validateBundle(dupOrgSlug, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate org slug must fail: %v", err)
	}

	// Duplicate enterprise slugs rejected.
	dupEntSlug := Bundle{
		Version: 1,
		Catalog: []CatalogRecord{{Ref: entRef1, State: "active", Version: 1}, {Ref: entRef2, State: "active", Version: 1}},
		Enterprises: []contracts.Enterprise{
			{Ref: entRef1, Slug: "same-ent", State: "active", Version: 1},
			{Ref: entRef2, Slug: "same-ent", State: "active", Version: 1},
		},
		Roles: []RoleRecord{
			{Ref: entRef1, Principal: alice, Role: "owner", State: "active", Version: 1},
			{Ref: entRef2, Principal: alice, Role: "owner", State: "active", Version: 1},
		},
		Owners: []OwnerRecord{{Ref: entRef1, Principal: alice, State: "active"}, {Ref: entRef2, Principal: alice, State: "active"}},
	}
	if err := validateBundle(dupEntSlug, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate enterprise slug must fail: %v", err)
	}

	// Active scope with zero active owners rejected.
	noActiveOwner := Bundle{
		Version:       1,
		Catalog:       []CatalogRecord{{Ref: ref1, State: "active", Version: 1}},
		Organizations: []contracts.Organization{{Ref: ref1, Slug: "no-own", State: "active", Version: 1}},
	}
	if err := validateBundle(noActiveOwner, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("active scope without active owner must fail: %v", err)
	}

	// Service principal in Memberships/Owners/Roles rejected; duplicate PKs rejected; trailing JSON rejected in DecodeBundle.
	svcOwner := Bundle{
		Version:       1,
		Catalog:       []CatalogRecord{{Ref: ref1, State: "active", Version: 1}},
		Organizations: []contracts.Organization{{Ref: ref1, Slug: "o1", State: "active", Version: 1}},
		Memberships:   []contracts.Membership{{TenantID: "t", OrganizationID: id1, Principal: svc, Role: "owner", State: "active", Version: 1}},
		Owners:        []OwnerRecord{{Ref: ref1, Principal: svc, State: "active"}},
	}
	if err := validateBundle(svcOwner, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("service owner must fail: %v", err)
	}

	dupMembers := Bundle{
		Version:       1,
		Catalog:       []CatalogRecord{{Ref: ref1, State: "active", Version: 1}},
		Organizations: []contracts.Organization{{Ref: ref1, Slug: "o1", State: "active", Version: 1}},
		Memberships: []contracts.Membership{
			{TenantID: "t", OrganizationID: id1, Principal: alice, Role: "owner", State: "active", Version: 1},
			{TenantID: "t", OrganizationID: id1, Principal: alice, Role: "owner", State: "active", Version: 1},
		},
		Owners: []OwnerRecord{{Ref: ref1, Principal: alice, State: "active"}},
	}
	if err := validateBundle(dupMembers, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate memberships must fail: %v", err)
	}

	dupGrants := Bundle{
		Version:       1,
		Catalog:       []CatalogRecord{{Ref: ref1, State: "active", Version: 1}},
		Organizations: []contracts.Organization{{Ref: ref1, Slug: "o1", State: "active", Version: 1}},
		Memberships:   []contracts.Membership{{TenantID: "t", OrganizationID: id1, Principal: alice, Role: "owner", State: "active", Version: 1}},
		Owners:        []OwnerRecord{{Ref: ref1, Principal: alice, State: "active"}},
		Grants: []GrantRecord{
			{Ref: ref1, Principal: svc, Role: "worker", State: "active", Version: 1},
			{Ref: ref1, Principal: svc, Role: "worker", State: "active", Version: 1},
		},
	}
	if err := validateBundle(dupGrants, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate grants must fail: %v", err)
	}

	dupRest := Bundle{
		Version:       1,
		Catalog:       []CatalogRecord{{Ref: ref1, State: "active", Version: 1}},
		Organizations: []contracts.Organization{{Ref: ref1, Slug: "o1", State: "active", Version: 1}},
		Memberships:   []contracts.Membership{{TenantID: "t", OrganizationID: id1, Principal: alice, Role: "owner", State: "active", Version: 1}},
		Owners:        []OwnerRecord{{Ref: ref1, Principal: alice, State: "active"}},
		Restrictions: []Restriction{
			{Ref: ref1, Action: "books.delete"},
			{Ref: ref1, Action: "books.delete"},
		},
	}
	if err := validateBundle(dupRest, "t"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate restrictions must fail: %v", err)
	}

	if _, err := DecodeBundle([]byte(`{"version":1}{"extra":1}`)); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("DecodeBundle trailing data must fail: %v", err)
	}
	if _, err := DecodeBundle([]byte(`{"version":1,"unknown_field":1}`)); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("DecodeBundle unknown field must fail: %v", err)
	}

	// NewModuleWithTenantProvider validation and runtime start.
	if _, err := NewModuleWithTenantProvider(identity, nil, authority{}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("nil tenantProvider: %v", err)
	}
	if _, err := NewModuleWithTenantProvider(identity, replacementProvider{}, authority{}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("non-tenant provider: %v", err)
	}
	mod, err := NewModuleWithTenantProvider(identity, scope.TenantScopeProvider{Identity: identity}, authority{})
	if err != nil {
		t.Fatalf("NewModuleWithTenantProvider: %v", err)
	}
	h, err := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, []config.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout": "1s", "uow.cleanup_timeout": "1s", "uow.hook_timeout": "1s", "uow.max_requires_new_depth": "2",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(context.Background(), []module.Module{mod, {Name: "app", Version: "0.1.0", RequiredScopeKinds: []string{"tenant", contracts.OrganizationKind}}}); err != nil {
		t.Fatalf("runtime Start with NewModuleWithTenantProvider: %v", err)
	}
	_ = h.Stop(context.Background())

	// Verify Migrations() and MigrationsFor(...) across all 3 engines including 4800017.
	if entries, err := fs.ReadDir(Migrations(), "."); err != nil || len(entries) < 2 {
		t.Fatalf("Migrations(): %v %v", entries, err)
	}
	my4800017, err := fs.ReadFile(MigrationsFor(dbport.EngineMySQL), "4800017_organization_v051.sql")
	if err != nil {
		t.Fatalf("MySQL 4800017 missing: %v", err)
	}
	myText := string(my4800017)
	for _, want := range []string{
		"information_schema.KEY_COLUMN_USAGE",
		"utf8mb4_bin",
		"fk_org_enterprise",
		"fk_org_mem_org",
		"fk_org_mem_tenant",
		"fk_ent_role_ent",
		"fk_ent_role_tenant",
		"fk_org_owners_scope",
		"fk_org_grants_scope",
		"fk_org_rest_scope",
		"CREATE TRIGGER `organization_tenant_owner_qualification`",
		"ownerless",
	} {
		if !strings.Contains(myText, want) {
			t.Fatalf("MySQL 4800017 missing %q", want)
		}
	}
	sq4800017, err := fs.ReadFile(MigrationsFor(dbport.EngineSQLite), "4800017_organization_v051.sql")
	if err != nil || !strings.Contains(string(sq4800017), "AFTER UPDATE OF `state` ON `pangolin_security_tenant_memberships`") {
		t.Fatalf("SQLite 4800017 invalid: err=%v", err)
	}
}

func TestSQLiteConcurrentOrganizationGovernance(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-conc")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	f.seedTenantMember(alice)
	aliceCtx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-race", IdempotencyKey: "k-erace"})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-race", IdempotencyKey: "k-orace"})
	if err != nil {
		t.Fatal(err)
	}

	// Barrier-synchronized concurrent CreateOrganization vs Archive(ent) + concurrent idempotent Suspend replays.
	start := make(chan struct{})
	var wg sync.WaitGroup
	var createErr, archiveErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, createErr = f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{
			TenantID: f.tenant, Slug: "org-child-race", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-child-race",
		})
	}()
	go func() {
		defer wg.Done()
		<-start
		archiveErr = f.store.Archive(aliceCtx, contracts.Command{
			Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-arch-race",
		})
	}()
	close(start)
	wg.Wait()

	// Invariant: NEVER both succeed (cannot create a child org inside an archived enterprise)!
	if createErr == nil && archiveErr == nil {
		t.Fatal("TOCTOU violation: both CreateOrganization and Archive(enterprise) succeeded concurrently")
	}

	// Concurrent Suspend with same idempotency key: one commits, subsequent replays succeed cleanly!
	suspCmd := contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-conc-susp"}
	if err := f.store.Suspend(aliceCtx, suspCmd); err != nil {
		t.Fatalf("initial Suspend: %v", err)
	}
	start2 := make(chan struct{})
	var wg2 sync.WaitGroup
	wg2.Add(4)
	for i := 0; i < 4; i++ {
		go func() {
			defer wg2.Done()
			<-start2
			if err := f.store.Suspend(aliceCtx, suspCmd); err != nil {
				t.Errorf("concurrent Suspend replay failed: %v", err)
			}
		}()
	}
	close(start2)
	wg2.Wait()
}

type mockExec struct {
	lastExecSQL string
	execErr     error
	rowVal      int64
	rowErr      error
}

type mockRow struct {
	val int64
	err error
}

func (r mockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) > 0 {
		if p, ok := dest[0].(*int64); ok {
			*p = r.val
		}
	}
	return nil
}

func (m *mockExec) DatabaseKey() string { return "mock" }
func (m *mockExec) Exec(_ context.Context, sql string, _ ...any) (dbport.ExecResult, error) {
	m.lastExecSQL = sql
	return dbport.ExecResult{RowsAffected: 1}, m.execErr
}
func (m *mockExec) QueryRowWrite(ctx context.Context, q string, args ...any) dbport.Row {
	return m.QueryRow(ctx, q, args...)
}
func (m *mockExec) QueryWrite(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return m.Query(ctx, q, args...)
}
func (m *mockExec) Query(context.Context, string, ...any) (dbport.Rows, error) {
	return nil, errors.New("unused")
}
func (m *mockExec) QueryRow(context.Context, string, ...any) dbport.Row {
	return mockRow{val: m.rowVal, err: m.rowErr}
}

type fakeTamperProvider struct{ binding scope.ScopeBinding }

func (p fakeTamperProvider) Kinds() []string { return []string{p.binding.Ref.Kind} }
func (p fakeTamperProvider) Resolve(context.Context, scope.PrincipalRef, scope.ScopeRef) (scope.ScopeBinding, error) {
	return p.binding, nil
}
func (p fakeTamperProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteGovernanceErrorPathsPermissionsAndEdgeCases(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-edge")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	ghost := scope.PrincipalRef{Kind: "user", ID: "ghost"}
	svc := scope.PrincipalRef{Kind: "service", ID: "bot-1"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	f.seedTenantMember(svc)

	aliceCtx := f.tenantCtx(alice)
	bobCtx := f.tenantCtx(bob)
	svcCtx := f.tenantCtx(svc)

	// 1. NewStore validation, MigrationsFor(Postgres), forUpdate, executor fallback, sqlAuthority errors.
	if _, err := NewStore(StoreOptions{
		AuthorityDB:   f.db,
		Manager:       f.mgr,
		Identity:      tenancy.Identity,
		Tenants:       tenancydb.Authority{DB: f.db, Dialect: dbport.SQLiteDialect},
		Permissions:   PermissionFunc(func(context.Context, Snapshot, string) error { return nil }),
		Effects:       EffectsFunc(func(context.Context, Change) error { return nil }),
		UseChecker:    UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) { return false, nil }),
		Idempotency:   f.store.options.Idempotency,
		PrivateSchema: "Invalid-Schema!",
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("NewStore invalid schema: got %v, want ErrInvalid", err)
	}
	pg3100004, err := fs.ReadFile(MigrationsFor(dbport.EnginePostgres), "3100004_owner_qualification.sql")
	if err != nil || len(pg3100004) == 0 {
		t.Fatalf("MigrationsFor(Postgres) missing 3100004: err=%v", err)
	}
	if got := (orgExecutor{dialect: dbport.PostgresDialect}).forUpdate(); got != " FOR UPDATE" {
		t.Fatalf("Postgres forUpdate = %q", got)
	}
	if got := (orgExecutor{dialect: dbport.MySQLDialect}).forUpdate(); got != " FOR UPDATE" {
		t.Fatalf("MySQL forUpdate = %q", got)
	}
	if got := (orgExecutor{dialect: dbport.SQLiteDialect}).forUpdate(); got != "" {
		t.Fatalf("SQLite forUpdate = %q", got)
	}
	if _, err := executor(context.Background(), false); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("executor outside UOW: %v", err)
	}
	if err := f.mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		oe, err := executor(uctx, false)
		if err != nil || oe.schema != "pangolin_organization" {
			t.Fatalf("default schema fallback: oe=%+v err=%v", oe, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("executor default schema Within: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	pgAuth := sqlAuthority{db: f.db, dialect: dbport.PostgresDialect}
	if _, err := pgAuth.BeginReadTx(canceledCtx); err == nil {
		t.Fatal("expected BeginReadTx error on canceled ctx")
	}
	if _, err := pgAuth.Query(canceledCtx, "SELECT 1"); err == nil {
		t.Fatal("expected Query error on canceled ctx")
	}
	liveTx, err := (sqlAuthority{db: f.db, dialect: dbport.SQLiteDialect}).BeginReadTx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := liveTx.Query(context.Background(), "SELECT * FROM nonexistent_table_xyz"); err == nil {
		t.Fatal("expected sqlAuthTx.Query error on bad table")
	}
	_ = liveTx.Rollback(context.Background())

	// 2. Service principal cannot create enterprise/org or join as owner; duplicate slug fails.
	if _, err := f.store.CreateEnterprise(svcCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "svc-ent", IdempotencyKey: "k-se"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service CreateEnterprise: %v", err)
	}
	if _, err := f.store.CreateOrganization(svcCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "svc-org", IdempotencyKey: "k-so"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service CreateOrganization: %v", err)
	}
	f.denyPerm["tenant.enterprise.create"] = true
	if _, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "denied-ent", IdempotencyKey: "k-de"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied CreateEnterprise: %v", err)
	}
	delete(f.denyPerm, "tenant.enterprise.create")

	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-main", IdempotencyKey: "k-em"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-main", IdempotencyKey: "k-em-dup"}); err == nil {
		t.Fatal("duplicate enterprise slug must fail")
	}

	// 3. CreateOrganization under invalid / nonexistent / denied / suspended enterprise.
	badID := "not-a-uuid"
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "o-badid", EnterpriseID: &badID, IdempotencyKey: "k-obad"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateOrganization bad enterprise ID: %v", err)
	}
	missingID := newID()
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "o-miss", EnterpriseID: &missingID, IdempotencyKey: "k-omiss"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateOrganization missing enterprise ID: %v", err)
	}
	f.denyPerm["tenant.organization.create"] = true
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "o-deny", IdempotencyKey: "k-odeny"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied standalone CreateOrganization: %v", err)
	}
	delete(f.denyPerm, "tenant.organization.create")

	standaloneOrg, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-solo", IdempotencyKey: "k-osolo"})
	if err != nil {
		t.Fatal(err)
	}
	childOrg, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-child", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-ochild"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-solo", IdempotencyKey: "k-osolo-dup"}); err == nil {
		t.Fatal("duplicate org slug must fail")
	}

	// 4. Tampered binding signature on non-UOW Authorize & Parent fails closed.
	tampered := scope.ScopeBinding{Ref: childOrg.Ref, Principal: alice, AuthorityRevision: "bogus.sig"}
	fakeReg, err := scope.NewRegistry(tenancy.Identity, fakeTamperProvider{binding: tampered})
	if err != nil {
		t.Fatal(err)
	}
	tamperedCtx, err := fakeReg.Bind(aliceCtx, childOrg.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Authorize(tamperedCtx, tampered, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorize tampered signature: %v", err)
	}
	if _, _, err := f.store.Parent(tamperedCtx, tampered); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Parent tampered signature: %v", err)
	}
	// Missing identity in snapshotWithStates -> ErrDenied.
	if _, err := f.store.snapshot(context.Background(), alice, childOrg.Ref); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("snapshot without identity: %v", err)
	}
	// Restriction denies action in targetPermissionWithStates!
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_restrictions(tenant_id,scope_kind,scope_id,action) VALUES (?,?,?,?)`,
		f.tenant, contracts.OrganizationKind, standaloneOrg.Ref.ID, "organization.membership.set",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-rest-deny"}, Principal: bob, Role: "member",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("restricted SetOrganizationMembership: %v", err)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`DELETE FROM pangolin_organization_restrictions WHERE tenant_id=?`, f.tenant,
	); err != nil {
		t.Fatal(err)
	}

	// 5. Membership, EnterpriseRole, AssignEnterprise negative/conflict/permission paths.
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 99, IdempotencyKey: "k-mver"}, Principal: bob, Role: "member",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetOrganizationMembership wrong version: %v", err)
	}
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-mghost"}, Principal: ghost, Role: "member",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SetOrganizationMembership non-tenant principal: %v", err)
	}
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-rm-none"}, Principal: bob,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveOrganizationMembership non-member: %v", err)
	}
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 99, IdempotencyKey: "k-rm-ver"}, Principal: bob,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("RemoveOrganizationMembership wrong version: %v", err)
	}
	// SetEnterpriseRole: cannot demote last Enterprise owner; non-tenant rejected; wrong version conflict.
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-ent-last"}, Principal: alice, Role: "manager",
	}); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("SetEnterpriseRole demote last owner: %v", err)
	}
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-ent-ghost"}, Principal: ghost, Role: "manager",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SetEnterpriseRole non-tenant: %v", err)
	}
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 99, IdempotencyKey: "k-ent-ver"}, Principal: bob, Role: "manager",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetEnterpriseRole wrong version: %v", err)
	}
	// Make bob an enterprise manager (NOT owner) so JoinAsOwner rejects him!
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k-ent-bob-mgr"}, Principal: bob, Role: "manager",
	}); err != nil {
		t.Fatalf("SetEnterpriseRole bob manager: %v", err)
	}

	// 6. JoinAsOwner negative paths: service principal, standalone org, non-owner manager, missing org, permission denied.
	if err := f.store.JoinAsOwner(svcCtx, contracts.Command{Target: childOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-jsvc"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("service JoinAsOwner: %v", err)
	}
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-jsolo"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("standalone JoinAsOwner: %v", err)
	}
	if err := f.store.JoinAsOwner(bobCtx, contracts.Command{Target: childOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-jmgr"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("manager JoinAsOwner: %v", err)
	}
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: scope.ScopeRef{TenantID: f.tenant, Kind: contracts.OrganizationKind, ID: newID()}, ExpectedVersion: 1, IdempotencyKey: "k-jmiss"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing org JoinAsOwner: %v", err)
	}
	f.denyPerm["enterprise.organization.join-as-owner"] = true
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: childOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-jdeny"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied JoinAsOwner: %v", err)
	}
	delete(f.denyPerm, "enterprise.organization.join-as-owner")

	// 7. AssignEnterprise: detach (EnterpriseID: nil), permission denied, wrong version.
	f.denyPerm["enterprise.organization.detach"] = true
	if _, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: childOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-det-deny"}, EnterpriseID: nil,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied detach AssignEnterprise: %v", err)
	}
	delete(f.denyPerm, "enterprise.organization.detach")
	if _, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: childOrg.Ref, ExpectedVersion: 99, IdempotencyKey: "k-det-ver"}, EnterpriseID: nil,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong version AssignEnterprise: %v", err)
	}
	detached, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: childOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-det-ok"}, EnterpriseID: nil,
	})
	if err != nil || detached.EnterpriseID != nil {
		t.Fatalf("detach AssignEnterprise: %+v err=%v", detached, err)
	}

	// 8. Suspend / JoinAsOwner on suspended / Archive with UseChecker error / Recover on archived & on enterprise.
	if err := f.store.Suspend(aliceCtx, contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 1, IdempotencyKey: "k-s1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-jsusp"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("JoinAsOwner on suspended org: %v", err)
	}
	f.inUseErr = errors.New("checker down")
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: detached.Ref, ExpectedVersion: 2, IdempotencyKey: "k-aerr"}); err == nil {
		t.Fatal("Archive with UseChecker error must fail")
	}
	f.inUseErr = nil
	if err := f.store.Archive(aliceCtx, contracts.Command{Target: detached.Ref, ExpectedVersion: 2, IdempotencyKey: "k-aok"}); err != nil {
		t.Fatal(err)
	}
	// Recover on archived org -> ErrConflict; Recover with ghost -> ErrDenied; Recover denied perm -> ErrDenied.
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: detached.Ref, ExpectedVersion: 3, IdempotencyKey: "k-rec-arch"}, bob); !errors.Is(err, ErrConflict) {
		t.Fatalf("Recover archived org: %v", err)
	}
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-rec-ghost"}, ghost); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Recover non-tenant principal: %v", err)
	}
	f.denyPerm["tenant.scope.recover"] = true
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: standaloneOrg.Ref, ExpectedVersion: 2, IdempotencyKey: "k-rec-deny"}, bob); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Recover denied perm: %v", err)
	}
	delete(f.denyPerm, "tenant.scope.recover")
	// Recover an Enterprise (covers EnterpriseKind branches in Recover!).
	if err := f.store.Suspend(aliceCtx, contracts.Command{Target: ent.Ref, ExpectedVersion: 2, IdempotencyKey: "k-esusp"}); err != nil {
		t.Fatal(err)
	}
	// CreateOrganization under suspended enterprise fails!
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "o-susp-ent", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "k-osusp"}); err == nil {
		t.Fatal("CreateOrganization under suspended enterprise must fail")
	}
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: ent.Ref, ExpectedVersion: 3, IdempotencyKey: "k-erec"}, bob); err != nil {
		t.Fatalf("Recover enterprise: %v", err)
	}

	// 9. ListEnterpriseOrganizations error paths & authorizeInput unknown action/input.
	if _, err := f.store.ListEnterpriseOrganizations(context.Background(), ent.Ref, contracts.PageRequest{Limit: 10}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListEnterpriseOrganizations no actor: %v", err)
	}
	if _, err := f.store.ListEnterpriseOrganizations(aliceCtx, ent.Ref, contracts.PageRequest{Limit: 10, Cursor: "!!!"}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("ListEnterpriseOrganizations bad cursor: %v", err)
	}
	if err := f.store.authorizeInput(aliceCtx, scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: f.tenant, Kind: "tenant", ID: f.tenant}, Principal: alice}, "custom.op", "unknown-type"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("authorizeInput unknown type: %v", err)
	}
	if err := f.store.authorizeInput(aliceCtx, scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: f.tenant, Kind: "tenant", ID: f.tenant}, Principal: alice}, "custom.cmd", contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "k"}); err != nil {
		t.Fatalf("authorizeInput generic command: %v", err)
	}

	// 10. Direct unit checks for MySQL SQL path in owner()/upsertRole() and non-user rejection.
	if err := owner(aliceCtx, standaloneOrg.Ref, svc, true); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("owner(service): %v", err)
	}
	mx := &mockExec{rowVal: 2}
	myOE := orgExecutor{ex: mx, schema: "pangolin_organization", dialect: dbport.MySQLDialect}
	if _, err := upsertRole(context.Background(), myOE, "organization_memberships", "organization_id", f.tenant, standaloneOrg.Ref.ID, svc, "owner"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("upsertRole(service): %v", err)
	}
	ver, err := upsertRole(context.Background(), myOE, "organization_memberships", "organization_id", f.tenant, standaloneOrg.Ref.ID, alice, "owner")
	if err != nil || ver != 2 || !strings.Contains(mx.lastExecSQL, "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("MySQL upsertRole: ver=%d err=%v sql=%q", ver, err, mx.lastExecSQL)
	}
	// Trigger owner() MySQL SQL generation via UOW context carrying MySQL dialect + mockExec check on error path.
	mx.execErr = errors.New("boom")
	if _, err := upsertRole(context.Background(), myOE, "organization_memberships", "organization_id", f.tenant, standaloneOrg.Ref.ID, alice, "owner"); err == nil {
		t.Fatal("expected upsertRole exec error")
	}
	mx.execErr = nil
	mx.rowErr = errors.New("scan boom")
	if _, err := upsertRole(context.Background(), myOE, "organization_memberships", "organization_id", f.tenant, standaloneOrg.Ref.ID, alice, "owner"); err == nil {
		t.Fatal("expected upsertRole queryRow error")
	}
}

func TestSQLiteTransferValidationExportAndImportEdgeCases(t *testing.T) {
	// 1. DecodeBundle empty / oversized.
	if _, err := DecodeBundle(nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("DecodeBundle(nil): %v", err)
	}
	if _, err := DecodeBundle(make([]byte, (16<<20)+1)); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("DecodeBundle(oversized): %v", err)
	}

	// 2. Build fixture with ALL 7 table types populated (including scope_grants + tenant & org restrictions) and Export/Import!
	f := newSQLiteOrgFixture(t, "t-xfer")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	svc := scope.PrincipalRef{Kind: "service", ID: "svc-x"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	f.seedTenantMember(svc)
	aliceCtx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-x", IdempotencyKey: "kx1"})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-x", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "kx2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_scope_grants(tenant_id,scope_kind,scope_id,principal_kind,principal_id,role,state,version) VALUES (?,?,?,?,?,'reader','active',1)`,
		f.tenant, contracts.OrganizationKind, org.Ref.ID, svc.Kind, svc.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_organization_restrictions(tenant_id,scope_kind,scope_id,action) VALUES (?,?,?,?),(?,?,?,?)`,
		f.tenant, "tenant", f.tenant, "books.bulk_delete",
		f.tenant, contracts.OrganizationKind, org.Ref.ID, "books.archive",
	); err != nil {
		t.Fatal(err)
	}

	// Export denied & canceled context.
	f.denyPerm["tenant.organization.export"] = true
	if _, err := f.store.Export(aliceCtx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Export denied: %v", err)
	}
	delete(f.denyPerm, "tenant.organization.export")
	if _, err := f.store.Export(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Export no actor: %v", err)
	}
	canceledAliceCtx, cancel := context.WithCancel(aliceCtx)
	cancel()
	if _, err := f.store.Export(canceledAliceCtx); err == nil {
		t.Fatal("Export canceled ctx must fail")
	}

	bundle, err := f.store.Export(aliceCtx)
	if err != nil {
		t.Fatalf("Export full bundle: %v", err)
	}
	if len(bundle.Grants) != 1 || len(bundle.Restrictions) != 2 {
		t.Fatalf("expected 1 grant and 2 restrictions, got %d / %d", len(bundle.Grants), len(bundle.Restrictions))
	}

	// validateBundle remaining negative mutations.
	checkInvalid := func(name string, mutate func(*Bundle)) {
		t.Helper()
		b := bundle
		b.Enterprises = append([]contracts.Enterprise(nil), bundle.Enterprises...)
		b.Organizations = append([]contracts.Organization(nil), bundle.Organizations...)
		b.Memberships = append([]contracts.Membership(nil), bundle.Memberships...)
		b.Roles = append([]RoleRecord(nil), bundle.Roles...)
		b.Grants = append([]GrantRecord(nil), bundle.Grants...)
		b.Restrictions = append([]Restriction(nil), bundle.Restrictions...)
		b.Owners = append([]OwnerRecord(nil), bundle.Owners...)
		b.Catalog = append([]CatalogRecord(nil), bundle.Catalog...)
		mutate(&b)
		if err := validateBundle(b, f.tenant); !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("validateBundle(%s): got %v, want ErrInvalid", name, err)
		}
	}
	checkInvalid("membership wrong tenant", func(b *Bundle) { b.Memberships[0].TenantID = "other" })
	checkInvalid("role wrong tenant", func(b *Bundle) { b.Roles[0].Ref.TenantID = "other" })
	checkInvalid("duplicate role", func(b *Bundle) { b.Roles = append(b.Roles, b.Roles[0]) })
	checkInvalid("grant wrong tenant", func(b *Bundle) { b.Grants[0].Ref.TenantID = "other" })
	checkInvalid("owner invalid state", func(b *Bundle) { b.Owners[0].State = "unknown" })
	checkInvalid("duplicate owner", func(b *Bundle) { b.Owners = append(b.Owners, b.Owners[0]) })
	checkInvalid("duplicate restriction", func(b *Bundle) { b.Restrictions = append(b.Restrictions, b.Restrictions[0]) })

	// Import into fresh target: permission denied, mismatched catalog version, then clean full import!
	f2 := newSQLiteOrgFixture(t, f.tenant)
	f2.seedTenantMember(alice)
	f2.seedTenantMember(bob)
	f2.seedTenantMember(svc)
	f2Ctx := f2.tenantCtx(alice)

	if err := f2.store.Import(context.Background(), bundle); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Import no actor: %v", err)
	}
	badBundle := bundle
	badBundle.Version = 2
	if err := f2.store.Import(f2Ctx, badBundle); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("Import invalid bundle: %v", err)
	}
	f2.denyPerm["tenant.organization.import"] = true
	if err := f2.store.Import(f2Ctx, bundle); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Import denied: %v", err)
	}
	delete(f2.denyPerm, "tenant.organization.import")

	// Pre-seed mismatched catalog row version -> Import must return ErrConflict and roll back.
	if _, err := f2.db.ExecContext(context.Background(),
		`INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES (?,?,?,'active',99)`,
		f.tenant, contracts.EnterpriseKind, ent.Ref.ID,
	); err != nil {
		t.Fatal(err)
	}
	if err := f2.store.Import(f2Ctx, bundle); !errors.Is(err, ErrConflict) {
		t.Fatalf("Import mismatched catalog version: %v", err)
	}
	if _, err := f2.db.ExecContext(context.Background(),
		`DELETE FROM pangolin_resource_scopes WHERE tenant_id=? AND scope_kind=?`, f.tenant, contracts.EnterpriseKind,
	); err != nil {
		t.Fatal(err)
	}
	if err := f2.store.Import(f2Ctx, bundle); err != nil {
		t.Fatalf("clean Import full bundle: %v", err)
	}
}

type faultAuthRows struct {
	nextCalls int
	maxRows   int
	scanErr   error
	rowsErr   error
	vals      []any
}

func (r *faultAuthRows) Next() bool {
	if r.nextCalls >= r.maxRows {
		return false
	}
	r.nextCalls++
	return true
}
func (r *faultAuthRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	for i := range dest {
		if i < len(r.vals) {
			switch d := dest[i].(type) {
			case *string:
				*d, _ = r.vals[i].(string)
			case *int64:
				*d, _ = r.vals[i].(int64)
			}
		}
	}
	return nil
}
func (r *faultAuthRows) Close()     {}
func (r *faultAuthRows) Err() error { return r.rowsErr }

type faultAuthTx struct {
	rowScanErr  error
	rowVals     []any
	queryFailAt int
	queryCalls  int
	queryErr    error
	rows        *faultAuthRows
	commitErr   error
}

type faultRow struct {
	vals []any
	err  error
}

func (r faultRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i := range dest {
		if i < len(r.vals) {
			switch d := dest[i].(type) {
			case *string:
				*d, _ = r.vals[i].(string)
			case *int64:
				*d, _ = r.vals[i].(int64)
			}
		}
	}
	return nil
}

func (t *faultAuthTx) QueryRow(context.Context, string, ...any) dbport.Row {
	return faultRow{vals: t.rowVals, err: t.rowScanErr}
}
func (t *faultAuthTx) Query(context.Context, string, ...any) (authRows, error) {
	t.queryCalls++
	if t.queryFailAt > 0 && t.queryCalls == t.queryFailAt {
		return nil, t.queryErr
	}
	if t.rows != nil {
		cp := *t.rows
		return &cp, nil
	}
	return &faultAuthRows{}, nil
}
func (t *faultAuthTx) Commit(context.Context) error   { return t.commitErr }
func (t *faultAuthTx) Rollback(context.Context) error { return nil }

type faultAuthority struct {
	beginErr error
	tx       *faultAuthTx
	queryErr error
	qRows    *faultAuthRows
}

func (a faultAuthority) BeginReadTx(context.Context) (authTx, error) {
	if a.beginErr != nil {
		return nil, a.beginErr
	}
	return a.tx, nil
}
func (a faultAuthority) Query(context.Context, string, ...any) (authRows, error) {
	if a.queryErr != nil {
		return nil, a.queryErr
	}
	cp := *a.qRows
	return &cp, nil
}

func TestSQLiteAuthorityFaultInjectionAndReauthTOCTOU(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-fault")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	aliceCtx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-f", IdempotencyKey: "kf1"})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-f", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "kf2"})
	if err != nil {
		t.Fatal(err)
	}
	orgCtx, err := f.registry.Bind(aliceCtx, org.Ref)
	if err != nil {
		t.Fatal(err)
	}
	orgBinding, _ := scope.Current(orgCtx)

	// 1. Authority failure propagation in snapshotWithStates, Parent, Export, and list.
	origAuth := f.store.authority
	dbErr := errors.New("authority db failure")
	snapVals := []any{"active", int64(1), int64(1), ent.Ref.ID, int64(1), "active", "owner"}

	f.store.authority = faultAuthority{beginErr: dbErr}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot BeginReadTx err: %v", err)
	}
	if _, _, err := f.store.Parent(orgCtx, orgBinding); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("Parent BeginReadTx err: %v", err)
	}
	if _, err := f.store.Export(aliceCtx); !errors.Is(err, dbErr) {
		t.Fatalf("Export BeginReadTx err: %v", err)
	}

	f.store.authority = faultAuthority{tx: &faultAuthTx{rowScanErr: dbErr}}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot QueryRow err: %v", err)
	}

	f.store.authority = faultAuthority{tx: &faultAuthTx{rowVals: snapVals, queryFailAt: 1, queryErr: dbErr}}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot restrictions Query err: %v", err)
	}

	f.store.authority = faultAuthority{tx: &faultAuthTx{rowVals: snapVals, rows: &faultAuthRows{maxRows: 1, scanErr: dbErr}}}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot restrictions Scan err: %v", err)
	}

	f.store.authority = faultAuthority{tx: &faultAuthTx{rowVals: snapVals, rows: &faultAuthRows{rowsErr: dbErr}}}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot restrictions rows.Err: %v", err)
	}

	f.store.authority = faultAuthority{tx: &faultAuthTx{rowVals: snapVals, commitErr: dbErr}}
	if _, err := f.store.snapshot(aliceCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("snapshot Commit err: %v", err)
	}

	// Export fails cleanly at every one of the 8 table reads and on scan error and invalid bundle!
	for step := 1; step <= 8; step++ {
		f.store.authority = faultAuthority{tx: &faultAuthTx{queryFailAt: step, queryErr: dbErr}}
		if _, err := f.store.Export(aliceCtx); !errors.Is(err, dbErr) {
			t.Fatalf("Export query fail step %d: got %v", step, err)
		}
	}
	f.store.authority = faultAuthority{tx: &faultAuthTx{rows: &faultAuthRows{maxRows: 1, scanErr: dbErr}}}
	if _, err := f.store.Export(aliceCtx); !errors.Is(err, dbErr) {
		t.Fatalf("Export row scan err: %v", err)
	}
	// Export with corrupt enterprise row (invalid slug) hits validateBundle failure!
	f.store.authority = faultAuthority{tx: &faultAuthTx{rows: &faultAuthRows{maxRows: 1, vals: []any{f.tenant, "bad-id", "BAD SLUG", "active", int64(1)}}}}
	if _, err := f.store.Export(aliceCtx); err == nil {
		t.Fatal("Export corrupt row must fail validation")
	}

	// list() fault paths: Query error, Scan error, rows.Err.
	f.store.authority = faultAuthority{queryErr: dbErr}
	if _, err := f.store.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 10}); !errors.Is(err, dbErr) {
		t.Fatalf("list Query err: %v", err)
	}
	f.store.authority = faultAuthority{qRows: &faultAuthRows{maxRows: 1, scanErr: dbErr}}
	if _, err := f.store.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 10}); !errors.Is(err, dbErr) {
		t.Fatalf("list Scan err: %v", err)
	}
	f.store.authority = faultAuthority{qRows: &faultAuthRows{rowsErr: dbErr}}
	if _, err := f.store.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 10}); !errors.Is(err, dbErr) {
		t.Fatalf("list rows.Err: %v", err)
	}
	f.store.authority = origAuth

	// 2. ListEnterpriseOrganizations wrong kind + permission denied; AssignEnterprise org perm denied.
	if _, err := f.store.ListEnterpriseOrganizations(aliceCtx, org.Ref, contracts.PageRequest{Limit: 10}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("ListEnterpriseOrganizations wrong kind: %v", err)
	}
	f.denyPerm["enterprise.organizations.list"] = true
	if _, err := f.store.ListEnterpriseOrganizations(aliceCtx, ent.Ref, contracts.PageRequest{Limit: 10}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListEnterpriseOrganizations denied: %v", err)
	}
	delete(f.denyPerm, "enterprise.organizations.list")

	f.denyPerm["organization.transfer"] = true
	if _, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "k-tr-deny"}, EnterpriseID: nil,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AssignEnterprise denied: %v", err)
	}
	delete(f.denyPerm, "organization.transfer")

	// 3. Defense-in-depth re-authorization TOCTOU: permission allowed at pre-check, revoked inside lock!
	origPerms := f.store.options.Permissions
	denyOnSecondCall := func(action string) func() {
		calls := 0
		f.store.options.Permissions = PermissionFunc(func(ctx context.Context, s Snapshot, a string) error {
			if a == action {
				calls++
				if calls >= 2 {
					return scope.ErrDenied
				}
			}
			return origPerms.Check(ctx, s, a)
		})
		return func() { f.store.options.Permissions = origPerms }
	}
	restore := denyOnSecondCall("tenant.enterprise.create")
	if _, err := f.store.CreateEnterprise(aliceCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "e-toctou", IdempotencyKey: "kt1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CreateEnterprise TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("tenant.organization.create")
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "o-toctou", IdempotencyKey: "kt2"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CreateOrganization standalone TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("enterprise.organization.create")
	if _, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "oc-toctou", EnterpriseID: &ent.Ref.ID, IdempotencyKey: "kt3"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CreateOrganization child TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("organization.membership.set")
	if _, err := f.store.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt4"}, Principal: bob, Role: "member",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SetOrganizationMembership TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("organization.membership.remove")
	if err := f.store.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt5"}, Principal: bob,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("RemoveOrganizationMembership TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("enterprise.role.set")
	if err := f.store.SetEnterpriseRole(aliceCtx, contracts.SetEnterpriseRole{
		Command: contracts.Command{Target: ent.Ref, ExpectedVersion: 1, IdempotencyKey: "kt6"}, Principal: bob, Role: "manager",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SetEnterpriseRole TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("organization.transfer")
	if _, err := f.store.AssignEnterprise(aliceCtx, contracts.AssignEnterprise{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt7"}, EnterpriseID: nil,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AssignEnterprise TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("enterprise.organization.join-as-owner")
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt8"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("JoinAsOwner TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("tenant.scope.recover")
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt9"}, bob); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Recover TOCTOU re-auth: %v", err)
	}
	restore()

	restore = denyOnSecondCall("tenant.scope.recover")
	if err := f.store.Resume(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 1, IdempotencyKey: "kt10"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Resume TOCTOU re-auth: %v", err)
	}
	restore()

	// Wrong ExpectedVersion on Suspend, JoinAsOwner, Recover, and lockTarget NotFound.
	if err := f.store.Suspend(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 99, IdempotencyKey: "kv1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Suspend wrong version: %v", err)
	}
	if err := f.store.JoinAsOwner(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 99, IdempotencyKey: "kv2"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("JoinAsOwner wrong version: %v", err)
	}
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: org.Ref, ExpectedVersion: 99, IdempotencyKey: "kv3"}, bob); !errors.Is(err, ErrConflict) {
		t.Fatalf("Recover wrong version: %v", err)
	}
	if err := f.store.Recover(aliceCtx, contracts.Command{Target: scope.ScopeRef{TenantID: f.tenant, Kind: contracts.OrganizationKind, ID: newID()}, ExpectedVersion: 1, IdempotencyKey: "kv4"}, bob); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Recover missing target: %v", err)
	}
}
