package ucharness

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

const actorCredKind = "uc-test-actor"

type actorToken struct {
	PrincipalID   string `json:"principal_id"`
	PrincipalKind string `json:"principal_kind"`
	Tenant        string `json:"tenant"`
	Method        string `json:"method"`
}

type actorVerifier struct{}

func (actorVerifier) Kind() string { return actorCredKind }

func (actorVerifier) Verify(_ context.Context, cred identity.Credential) (identity.Result, error) {
	var tok actorToken
	if err := json.Unmarshal([]byte(cred.Value), &tok); err != nil {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	if tok.PrincipalID == "" || tok.PrincipalKind == "" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	method := tok.Method
	if method == "" {
		method = "uc-harness"
	}
	return identity.Result{
		Status: identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{
			ID:   tok.PrincipalID,
			Kind: tok.PrincipalKind,
		},
		Tenant: tok.Tenant,
		Method: method,
	}, nil
}

// MemoryAuthority is a concurrency-safe mutable tenancy.Authority for pure-Go or custom tests.
type MemoryAuthority struct {
	mu      sync.RWMutex
	members map[string]string // key: tenant|kind|id -> revision (empty = revoked)
}

// NewMemoryAuthority creates an empty MemoryAuthority.
func NewMemoryAuthority() *MemoryAuthority {
	return &MemoryAuthority{members: make(map[string]string)}
}

func memberKey(tenant, kind, id string) string {
	return tenant + "\x00" + kind + "\x00" + id
}

// Grant sets or updates an active membership revision.
func (a *MemoryAuthority) Grant(tenant string, p scope.PrincipalRef, revision string) {
	if revision == "" {
		revision = "rev-1"
	}
	a.mu.Lock()
	a.members[memberKey(tenant, p.Kind, p.ID)] = revision
	a.mu.Unlock()
}

// Revoke removes an active membership.
func (a *MemoryAuthority) Revoke(tenant string, p scope.PrincipalRef) {
	a.mu.Lock()
	delete(a.members, memberKey(tenant, p.Kind, p.ID))
	a.mu.Unlock()
}

// Check implements tenancy.Authority.
func (a *MemoryAuthority) Check(_ context.Context, p scope.PrincipalRef, tenant string) (string, error) {
	a.mu.RLock()
	rev := a.members[memberKey(tenant, p.Kind, p.ID)]
	a.mu.RUnlock()
	if rev == "" {
		return "", scope.ErrDenied
	}
	return rev, nil
}

// Actors builds trusted security contexts via real identity.Pipeline, tenancy.Resolver, and scope.Registry.
// Never constructs binding structs by hand.
type Actors struct {
	Pipeline *identity.Pipeline
	Resolver *tenancy.Resolver
	Registry *scope.Registry

	env    *Env
	mem    *MemoryAuthority
	permFn func(context.Context, scope.ScopeBinding, string) error
}

// ActorsOption configures optional providers or permission functions on Actors.
type ActorsOption func(*actorsConfig)

type actorsConfig struct {
	permFn         func(context.Context, scope.ScopeBinding, string) error
	extraProviders []scope.ScopeProvider
	authority      tenancy.Authority
}

// WithPermissionFunc overrides the tenant provider permission callback.
func WithPermissionFunc(fn func(context.Context, scope.ScopeBinding, string) error) ActorsOption {
	return func(c *actorsConfig) { c.permFn = fn }
}

// WithScopeProviders registers additional ScopeProviders (e.g. organization.Provider) in the Registry.
func WithScopeProviders(providers ...scope.ScopeProvider) ActorsOption {
	return func(c *actorsConfig) { c.extraProviders = append(c.extraProviders, providers...) }
}

// WithAuthority supplies a custom tenancy.Authority instead of the default DB/memory authority.
func WithAuthority(auth tenancy.Authority) ActorsOption {
	return func(c *actorsConfig) { c.authority = auth }
}

// NewActors creates an Actors builder backed by env's DB (when migrated) or MemoryAuthority when env is nil.
func NewActors(t *testing.T, env *Env, opts ...ActorsOption) *Actors {
	t.Helper()
	cfg := actorsConfig{
		permFn: func(context.Context, scope.ScopeBinding, string) error { return nil },
	}
	for _, o := range opts {
		o(&cfg)
	}

	var auth tenancy.Authority
	var mem *MemoryAuthority
	if cfg.authority != nil {
		auth = cfg.authority
	} else if env != nil && env.WorkerDB != nil {
		// Production scope/tenant authority runs as pangolin_worker (PANGOLIN_AUTHORITY_DSN).
		auth = tenancydb.Authority{DB: env.WorkerDB, Dialect: env.Dialect}
	} else {
		mem = NewMemoryAuthority()
		auth = mem
	}

	pipeline, err := identity.NewPipeline(actorVerifier{})
	if err != nil {
		t.Fatalf("identity.NewPipeline: %v", err)
	}
	resolver, err := tenancy.NewResolver(identity.Identity, auth)
	if err != nil {
		t.Fatalf("tenancy.NewResolver: %v", err)
	}

	providers := []scope.ScopeProvider{
		tenancy.Provider{Authority: auth, Permission: cfg.permFn},
	}
	providers = append(providers, cfg.extraProviders...)

	registry, err := scope.NewRegistry(tenancy.Identity, providers...)
	if err != nil {
		t.Fatalf("scope.NewRegistry: %v", err)
	}

	return &Actors{
		Pipeline: pipeline,
		Resolver: resolver,
		Registry: registry,
		env:      env,
		mem:      mem,
		permFn:   cfg.permFn,
	}
}

// GrantTenant grants active tenant membership for principal in the backing authority (DB or memory).
func (a *Actors) GrantTenant(t *testing.T, tenant string, p scope.PrincipalRef, revision int64) {
	t.Helper()
	if revision <= 0 {
		revision = 1
	}
	if a.mem != nil {
		a.mem.Grant(tenant, p, fmt.Sprintf("%d", revision))
		return
	}
	if a.env == nil || a.env.DB == nil {
		t.Fatalf("Actors.GrantTenant: no backing DB or MemoryAuthority")
	}
	tbl := a.env.Dialect.Table("pangolin_security", "tenant_memberships")
	var query string
	switch a.env.Engine {
	case Postgres:
		query = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, principal_kind, principal_id, state, revision) VALUES ($1, $2, $3, 'active', $4) "+
				"ON CONFLICT (tenant_id, principal_kind, principal_id) DO UPDATE SET state='active', revision=EXCLUDED.revision",
			tbl,
		)
	case MySQL:
		query = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, principal_kind, principal_id, state, revision) VALUES (?, ?, ?, 'active', ?) "+
				"ON DUPLICATE KEY UPDATE state='active', revision=VALUES(revision)",
			tbl,
		)
	default:
		query = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, principal_kind, principal_id, state, revision) VALUES (?, ?, ?, 'active', ?) "+
				"ON CONFLICT (tenant_id, principal_kind, principal_id) DO UPDATE SET state='active', revision=excluded.revision",
			tbl,
		)
	}
	if _, err := a.env.MigrationDB().ExecContext(context.Background(), query, tenant, p.Kind, p.ID, revision); err != nil {
		t.Fatalf("GrantTenant(%s, %s/%s): %v", tenant, p.Kind, p.ID, err)
	}
}

// EnsureScope registers a scope ref as active in the neutral resource_scopes catalog table.
func (a *Actors) EnsureScope(t *testing.T, ref scope.ScopeRef) {
	t.Helper()
	if a.env == nil || a.env.DB == nil {
		return
	}
	tbl := a.env.Dialect.Table("pangolin", "resource_scopes")
	var query string
	switch a.env.Engine {
	case Postgres:
		query = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, state, version) VALUES ($1, $2, $3, 'active', 1) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id) DO NOTHING",
			tbl,
		)
	case MySQL:
		query = fmt.Sprintf(
			"INSERT IGNORE INTO %s (tenant_id, scope_kind, scope_id, state, version) VALUES (?, ?, ?, 'active', 1)",
			tbl,
		)
	default:
		query = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, state, version) VALUES (?, ?, ?, 'active', 1) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id) DO NOTHING",
			tbl,
		)
	}
	if _, err := a.env.MigrationDB().ExecContext(context.Background(), query, ref.TenantID, ref.Kind, ref.ID); err != nil {
		t.Fatalf("EnsureScope(%+v): %v", ref, err)
	}
}

// RevokeTenant marks a principal's tenant membership as revoked.
func (a *Actors) RevokeTenant(t *testing.T, tenant string, p scope.PrincipalRef) {
	t.Helper()
	if a.mem != nil {
		a.mem.Revoke(tenant, p)
		return
	}
	tbl := a.env.Dialect.Table("pangolin_security", "tenant_memberships")
	p1, p2, p3 := a.env.Dialect.Placeholder(1), a.env.Dialect.Placeholder(2), a.env.Dialect.Placeholder(3)
	query := fmt.Sprintf("UPDATE %s SET state='revoked', revision=revision+1 WHERE tenant_id=%s AND principal_kind=%s AND principal_id=%s", tbl, p1, p2, p3)
	if _, err := a.env.MigrationDB().ExecContext(context.Background(), query, tenant, p.Kind, p.ID); err != nil {
		t.Fatalf("RevokeTenant(%s, %s/%s): %v", tenant, p.Kind, p.ID, err)
	}
}

// AsUser ensures user membership (if not already granted? No, grants if DB/mem has no entry? Wait: let's provide EnsureUser vs AsUser: AsUser grants if absent or always ensures active membership? Wait: if a test revokes membership and calls AsUser expecting rejection, auto-granting would mask revocation! Wait: let's have AsUser authenticate+resolve+bind, and GrantUser / SeedUser, OR AsUser auto-grants only the first time for convenience? Better: AsUser ensures membership on first sight? No, explicit GrantTenant OR AsUser grants if not explicitly revoked, wait - even cleaner: AsUser grants active membership if not present in DB? Actually let's check: in tests, `actors.AsUser(t, "t-alpha", "alice")` is super ergonomic if it ensures alice is a member of t-alpha unless RevokeTenant was called, OR we can have `AsUser` ensure active membership and `BindUser` / `TryAsUser` not auto-grant!).
// Let's provide BOTH:
// - AsUser(t, tenant, userID) -> grants active membership (if not already active) and returns bound context (fails test on error).
// - TryAsUser(ctx, tenant, userID) -> authenticates, resolves, and binds WITHOUT auto-granting, returning (ctx, err).
// - AsService(t, tenant, serviceID) -> grants service membership and returns bound context.
// - AsHost(t, hostUserID) -> grants membership in tenancy.DefaultHostTenantID ("host") and returns bound context.
// - AsUserInScope(t, tenant, userID, ref) -> binds a custom scope (e.g. organization) after tenant resolution.
func (a *Actors) ensureActive(t *testing.T, tenant string, p scope.PrincipalRef) {
	t.Helper()
	if a.mem != nil {
		a.mem.mu.RLock()
		_, exists := a.mem.members[memberKey(tenant, p.Kind, p.ID)]
		a.mem.mu.RUnlock()
		if !exists {
			a.mem.Grant(tenant, p, "1")
		}
		return
	}
	if a.env == nil || a.env.DB == nil {
		return
	}
	tbl := a.env.Dialect.Table("pangolin_security", "tenant_memberships")
	p1, p2, p3 := a.env.Dialect.Placeholder(1), a.env.Dialect.Placeholder(2), a.env.Dialect.Placeholder(3)
	var state string
	err := a.env.DB.QueryRowContext(
		context.Background(),
		fmt.Sprintf("SELECT state FROM %s WHERE tenant_id=%s AND principal_kind=%s AND principal_id=%s", tbl, p1, p2, p3),
		tenant, p.Kind, p.ID,
	).Scan(&state)
	if err == nil {
		// Already has a row (active or revoked) — respect current state!
		return
	}
	a.GrantTenant(t, tenant, p, 1)
}

func (a *Actors) authenticate(ctx context.Context, p scope.PrincipalRef, tenant string) (context.Context, error) {
	raw, err := json.Marshal(actorToken{
		PrincipalID:   p.ID,
		PrincipalKind: p.Kind,
		Tenant:        tenant,
	})
	if err != nil {
		return nil, err
	}
	return a.Pipeline.AuthenticateCredential(ctx, identity.Credential{
		Kind:  actorCredKind,
		Value: string(raw),
	})
}

// TryAsUser authenticates, resolves tenant, and binds tenant scope without auto-granting membership.
func (a *Actors) TryAsUser(ctx context.Context, tenant, userID string) (context.Context, error) {
	return a.TryAsPrincipal(ctx, tenant, scope.PrincipalRef{ID: userID, Kind: identity.PrincipalUser}, scope.ScopeRef{
		TenantID: tenant,
		Kind:     "tenant",
		ID:       tenant,
	})
}

// TryAsPrincipal authenticates, resolves tenant, and binds ref without auto-granting membership.
func (a *Actors) TryAsPrincipal(ctx context.Context, tenant string, p scope.PrincipalRef, ref scope.ScopeRef) (context.Context, error) {
	authCtx, err := a.authenticate(ctx, p, tenant)
	if err != nil {
		return nil, err
	}
	tenCtx, err := a.Resolver.Resolve(authCtx, tenant, "")
	if err != nil {
		return nil, err
	}
	return a.Registry.Bind(tenCtx, ref)
}

// AsUser returns a fully authenticated, tenant-resolved, and scope-bound context for a user.
// If the user has no existing membership row for tenant, an active membership is seeded.
func (a *Actors) AsUser(t *testing.T, tenant, userID string) context.Context {
	t.Helper()
	p := scope.PrincipalRef{ID: userID, Kind: identity.PrincipalUser}
	a.ensureActive(t, tenant, p)
	ctx, err := a.TryAsUser(context.Background(), tenant, userID)
	if err != nil {
		t.Fatalf("Actors.AsUser(%s, %s): %v", tenant, userID, err)
	}
	return ctx
}

// AsUserInScope returns a fully bound context for an explicit ScopeRef (e.g., organization).
func (a *Actors) AsUserInScope(t *testing.T, tenant, userID string, ref scope.ScopeRef) context.Context {
	t.Helper()
	p := scope.PrincipalRef{ID: userID, Kind: identity.PrincipalUser}
	a.ensureActive(t, tenant, p)
	ctx, err := a.TryAsPrincipal(context.Background(), tenant, p, ref)
	if err != nil {
		t.Fatalf("Actors.AsUserInScope(%s, %s, %+v): %v", tenant, userID, ref, err)
	}
	return ctx
}

// AsService returns a fully bound context for a service principal in tenant.
func (a *Actors) AsService(t *testing.T, tenant, serviceID string) context.Context {
	t.Helper()
	p := scope.PrincipalRef{ID: serviceID, Kind: identity.PrincipalService}
	a.ensureActive(t, tenant, p)
	ctx, err := a.TryAsPrincipal(context.Background(), tenant, p, scope.ScopeRef{
		TenantID: tenant,
		Kind:     "tenant",
		ID:       tenant,
	})
	if err != nil {
		t.Fatalf("Actors.AsService(%s, %s): %v", tenant, serviceID, err)
	}
	return ctx
}

// AsHost returns a fully bound context for a host principal in DefaultHostTenantID ("host").
func (a *Actors) AsHost(t *testing.T, hostUserID string) context.Context {
	t.Helper()
	return a.AsUser(t, tenancy.DefaultHostTenantID, hostUserID)
}
