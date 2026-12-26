// Package pangolintest provides a public, zero-boilerplate integration test
// harness for panGOlin applications and modules. It boots a real temporary
// SQLite database (unless a caller supplies Database or SQLDB), executes real
// Goose framework migrations, wires real UnitOfWork, identity.Pipeline,
// security/scope, security/policy, deterministic Clock/UID, and optional
// kernel/runtime root modules.
package pangolintest

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

const (
	minMigrationVersion int64 = 1
	maxMigrationVersion int64 = 999999999
	defaultTestTimeout        = 5 * time.Second
	defaultMaxBodyBytes int64 = 1 << 20
)

// ActorSpec describes an authenticated (or opt-in anonymous) principal and its
// exact scope grants, denies, roles, and optional API key permission ceiling.
type ActorSpec struct {
	PrincipalID   string
	PrincipalKind string
	TenantID      string
	ScopeKind     string
	ScopeID       string
	Roles         []string
	Grants        []string
	Denies        []string
	// APIKeyCeiling, when non-nil, authenticates the actor as an API key
	// whose KeyDelegation allows only the listed permission codes.
	APIKeyCeiling []string
}

// Options configures a Harness created by New.
type Options struct {
	// Modules are optional root-composition modules started via runtime.StartRoot.
	Modules []any
	// Migrations lists caller module migrations applied after framework core tables.
	Migrations []migration.ModuleMigrations
	// MigrationFS supplies the embedded SQL files referenced by Migrations.
	MigrationFS fs.FS
	// Permissions declares authoritative permission definitions. When non-empty,
	// GrantAuthorizer enforces strict Registry validation against these definitions.
	Permissions []policy.PermissionDefinition
	// Database overrides the default temporary SQLite database.Resource.
	Database database.Resource
	// SQLDB adapts an existing *sql.DB (when Database is nil).
	SQLDB *sql.DB
	// Clock overrides the default clock.NewSentinelFake().
	Clock clock.Clock
	// UID overrides the default uid.NewSequentialFake(1).
	UID uid.Generator
	// Cache overrides the default isolated kernel/cache.Memory backed by Clock.
	Cache kcache.Store
	// ConfigSources are passed to runtime.New when Modules is non-empty.
	ConfigSources []config.Source
	// ScopeKinds registers additional custom or overriding scope kinds.
	ScopeKinds []scope.KindRegistration
}

// HTTPResponse captures an HTTP response produced by Harness.CallHTTP.
type HTTPResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	Problem    *phttp.Problem
}

// AuditEntry is a persisted row read from pangolin_audit records.
type AuditEntry struct {
	ID            string
	TenantID      string
	ScopeKind     string
	ScopeID       string
	PrincipalKind string
	PrincipalID   string
	Action        string
	Resource      string
	Result        string
	Trace         string
	Duration      time.Duration
	At            string
}

// Harness owns the isolated database, real core services, and helper methods
// for one test case.
type Harness struct {
	clk      clock.Clock
	uid      uid.Generator
	cache    kcache.Store
	dbRes    database.Resource
	sqlDB    *sql.DB
	dialect  database.Dialect
	uow      uow.UnitOfWorkManager
	store    *policy.MemoryGrantStore
	permReg  *policy.Registry
	authz    *policy.GrantAuthorizer
	scopeReg *scope.Registry
	host     runtime.Host

	mu     sync.Mutex
	tokens map[string]ActorSpec
}

// New initializes an isolated Harness and registers bounded cleanup on t.
func New(t testing.TB, opts Options) *Harness {
	t.Helper()
	clk := opts.Clock
	if clk == nil {
		clk = clock.NewSentinelFake()
	}
	uidGen := opts.UID
	if uidGen == nil {
		uidGen = uid.NewSequentialFake(1)
	}
	cacheStore := opts.Cache
	if kcache.IsNilStore(cacheStore) {
		var cErr error
		cacheStore, cErr = kcache.NewMemory(kcache.DefaultOptions().MemoryCapacity, clk)
		if cErr != nil {
			t.Fatalf("pangolintest: create cache store: %v", cErr)
		}
	}

	dbRes, sqlDB, ownDB, err := openDatabase(t, opts)
	if err != nil {
		t.Fatalf("pangolintest: open database: %v", err)
	}
	if ownDB && sqlDB != nil {
		t.Cleanup(func() {
			_ = sqlDB.Close()
		})
	}
	dialect := database.PostgresDialect
	if dp, ok := dbRes.(interface{ Dialect() database.Dialect }); ok {
		dialect = dp.Dialect().Effective()
	}

	if sqlDB != nil {
		if err := applyMigrations(t.Context(), sqlDB, dialect, opts); err != nil {
			t.Fatalf("pangolintest: apply migrations: %v", err)
		}
	}

	mgr, err := uow.NewManager(dbRes, uow.DefaultOptions{
		DefaultTimeout:      defaultTestTimeout,
		CleanupTimeout:      defaultTestTimeout,
		HookTimeout:         defaultTestTimeout,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("pangolintest: create uow manager: %v", err)
	}

	permBuilder := policy.NewDefinitionBuilder()
	if err := policy.RegisterManagementPermissions(permBuilder); err != nil {
		t.Fatalf("pangolintest: register management permissions: %v", err)
	}
	for _, def := range opts.Permissions {
		permBuilder.Add(def)
	}
	permReg, err := permBuilder.Build()
	if err != nil {
		t.Fatalf("pangolintest: build permission registry: %v", err)
	}

	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	authz := &policy.GrantAuthorizer{
		Store: store,
	}
	if len(opts.Permissions) > 0 {
		authz.Registry = permReg
	}

	scopeReg, err := buildScopeRegistry(authz, opts.ScopeKinds)
	if err != nil {
		t.Fatalf("pangolintest: build scope registry: %v", err)
	}
	authz.Ancestry = scopeReg

	h := &Harness{
		clk:      clk,
		uid:      uidGen,
		cache:    cacheStore,
		dbRes:    dbRes,
		sqlDB:    sqlDB,
		dialect:  dialect,
		uow:      mgr,
		store:    store,
		permReg:  permReg,
		authz:    authz,
		scopeReg: scopeReg,
		tokens:   map[string]ActorSpec{},
	}

	if len(opts.Modules) > 0 {
		sources := append([]config.Source{{
			Name: "defaults",
			Values: map[string]string{
				"uow.default_timeout":        "5s",
				"uow.cleanup_timeout":        "5s",
				"uow.hook_timeout":           "5s",
				"uow.max_requires_new_depth": "4",
			},
		}}, opts.ConfigSources...)
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   defaultTestTimeout,
			CleanupTimeout: defaultTestTimeout,
			Clock:          clk,
			UID:            uidGen,
			Cache:          cacheStore,
		}, sources)
		if err != nil {
			t.Fatalf("pangolintest: create runtime host: %v", err)
		}
		startCtx, cancel := context.WithTimeout(t.Context(), defaultTestTimeout)
		defer cancel()
		if err := runtime.StartRoot(startCtx, host, opts.Modules...); err != nil {
			t.Fatalf("pangolintest: start root modules: %v", err)
		}
		h.host = host
		t.Cleanup(func() {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), defaultTestTimeout)
			defer stopCancel()
			_ = host.Stop(stopCtx)
		})
	}
	return h
}

func openDatabase(t testing.TB, opts Options) (database.Resource, *sql.DB, bool, error) {
	if opts.Database != nil {
		var sqlDB *sql.DB
		if p, ok := opts.Database.(interface{ Pool() *sql.DB }); ok {
			sqlDB = p.Pool()
		}
		return opts.Database, sqlDB, false, nil
	}
	if opts.SQLDB != nil {
		wrapped, err := sqlite.Wrap(opts.SQLDB, "pangolintest")
		if err != nil {
			return nil, nil, false, err
		}
		return wrapped, opts.SQLDB, false, nil
	}
	dbPath := filepath.Join(t.TempDir(), "pangolintest.db")
	opened, err := sqlite.Open(sqlite.Config{
		Path:    dbPath,
		MaxOpen: 4,
		Key:     "pangolintest",
	})
	if err != nil {
		return nil, nil, false, err
	}
	//archguard:allow-raw-sql reason=pangolintest runs Goose migrations and read-only audit/outbox assertions on isolated test DB
	return opened, opened.Pool(), true, nil
}

func applyMigrations(ctx context.Context, db *sql.DB, dialect database.Dialect, opts Options) error {
	engine := dialect.Engine
	fsMap := map[string]fs.FS{
		"tenancy":     tenancydb.MigrationsFor(engine),
		"scope":       migration.ScopeMigrationsFor(engine),
		"audit":       audit.MigrationsFor(engine),
		"events":      eventsdb.MigrationsFor(engine),
		"idempotency": idempotency.MigrationsFor(engine),
	}
	mods := []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"},
		{Module: "audit", DependsOn: []string{"tenancy"}, Directory: "audit"},
		{Module: "events", DependsOn: []string{"scope"}, Directory: "events"},
		{Module: "idempotency", DependsOn: []string{"scope"}, Directory: "idempotency"},
	}
	for _, m := range opts.Migrations {
		dir := strings.TrimSpace(m.Directory)
		if dir == "" {
			dir = m.Module
			m.Directory = dir
		}
		if opts.MigrationFS != nil {
			sub := opts.MigrationFS
			if info, err := fs.Stat(opts.MigrationFS, dir); err == nil && info.IsDir() {
				if subFS, err := fs.Sub(opts.MigrationFS, dir); err == nil {
					sub = subFS
				}
			}
			fsMap[dir] = sub
		}
		mods = append(mods, m)
	}
	runner, err := migration.New(db, dialect, migration.JoinFS(fsMap), minMigrationVersion, maxMigrationVersion)
	if err != nil {
		return err
	}
	applyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return runner.Apply(applyCtx, mods)
}

type harnessScopeProvider struct {
	kinds []string
	authz *policy.GrantAuthorizer
}

func (p *harnessScopeProvider) Kinds() []string { return p.kinds }

func (p *harnessScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if principal.Kind != identity.PrincipalUser && principal.Kind != identity.PrincipalService {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         principal,
		AuthorityRevision: "test-rev-1",
	}, nil
}

func (p *harnessScopeProvider) ResolveAnonymous(_ context.Context, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous},
		AuthorityRevision: "test-anon-1",
	}, nil
}

func (p *harnessScopeProvider) Authorize(ctx context.Context, _ scope.ScopeBinding, permission string) error {
	return p.authz.Authorize(ctx, permission)
}

func (p *harnessScopeProvider) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	switch b.Ref.Kind {
	case "org.enterprise", "org.organization":
		return []scope.ParentLink{{
			Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID},
			EdgeMode: scope.GovernanceOnly,
		}}, nil
	default:
		return nil, nil
	}
}

func buildScopeRegistry(authz *policy.GrantAuthorizer, extras []scope.KindRegistration) (*scope.Registry, error) {
	builder, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		return nil, err
	}
	overridden := map[string]bool{}
	for _, reg := range extras {
		overridden[reg.Kind] = true
	}
	defaultKinds := []string{"tenant", "org.enterprise", "org.organization"}
	var builtinKinds []string
	for _, k := range defaultKinds {
		if !overridden[k] {
			builtinKinds = append(builtinKinds, k)
		}
	}
	if len(builtinKinds) > 0 {
		prov := &harnessScopeProvider{kinds: builtinKinds, authz: authz}
		for _, k := range builtinKinds {
			reg := scope.KindRegistration{
				Kind:     k,
				Provider: prov,
			}
			if k != "tenant" && !overridden["tenant"] {
				reg.Parents = []scope.ParentEdge{{
					ParentKind: "tenant",
					Mode:       scope.GovernanceOnly,
					Optional:   true,
				}}
			}
			if err := builder.RegisterKind(reg); err != nil {
				return nil, err
			}
		}
	}
	for _, reg := range extras {
		if err := builder.RegisterKind(reg); err != nil {
			return nil, err
		}
	}
	return builder.Build()
}

// Clock returns the harness's deterministic Clock.
func (h *Harness) Clock() clock.Clock { return h.clk }

// UID returns the harness's deterministic uid.Generator.
func (h *Harness) UID() uid.Generator { return h.uid }

// Cache returns the harness's shared kernel/cache.Store.
func (h *Harness) Cache() kcache.Store { return h.cache }

// UOW returns the harness's real UnitOfWorkManager.
func (h *Harness) UOW() uow.UnitOfWorkManager { return h.uow }

// DB returns the underlying database.Resource.
func (h *Harness) DB() database.Resource { return h.dbRes }

// Dialect returns the active database.Dialect.
func (h *Harness) Dialect() database.Dialect { return h.dialect }

// ScopeRegistry returns the sealed scope.Registry.
func (h *Harness) ScopeRegistry() *scope.Registry { return h.scopeReg }

// Authorizer returns the real policy.GrantAuthorizer.
func (h *Harness) Authorizer() *policy.GrantAuthorizer { return h.authz }

// GrantStore returns the backing policy.MemoryGrantStore.
func (h *Harness) GrantStore() *policy.MemoryGrantStore { return h.store }

// PermissionRegistry returns the built policy.Registry.
func (h *Harness) PermissionRegistry() *policy.Registry { return h.permReg }

// Host returns the started runtime.Host when Options.Modules was non-empty.
func (h *Harness) Host() runtime.Host { return h.host }

func normalizeActor(actor ActorSpec) (ActorSpec, scope.ScopeRef) {
	if strings.TrimSpace(actor.PrincipalKind) == "" {
		actor.PrincipalKind = identity.PrincipalUser
	}
	if strings.TrimSpace(actor.PrincipalID) == "" {
		if actor.PrincipalKind == scope.PrincipalAnonymous {
			actor.PrincipalID = scope.PrincipalAnonymous
		} else {
			actor.PrincipalID = "u-test"
		}
	}
	if strings.TrimSpace(actor.TenantID) == "" {
		actor.TenantID = "t-test"
	}
	if strings.TrimSpace(actor.ScopeKind) == "" {
		actor.ScopeKind = "tenant"
	}
	if strings.TrimSpace(actor.ScopeID) == "" {
		if actor.ScopeKind == "tenant" {
			actor.ScopeID = actor.TenantID
		} else {
			actor.ScopeID = "s-test"
		}
	}
	return actor, scope.ScopeRef{
		TenantID: actor.TenantID,
		Kind:     actor.ScopeKind,
		ID:       actor.ScopeID,
	}
}

type actorVerifier struct {
	kind   string
	actor  ActorSpec
	target scope.ScopeRef
}

func (v actorVerifier) Kind() string { return v.kind }

func (v actorVerifier) Verify(_ context.Context, _ identity.Credential) (identity.Result, error) {
	principal := scope.PrincipalRef{Kind: v.actor.PrincipalKind, ID: v.actor.PrincipalID}
	res := identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: principal,
		Tenant:    v.actor.TenantID,
		Method:    identity.MethodJWT,
	}
	if v.actor.APIKeyCeiling != nil {
		keyID := "test-key-" + v.actor.PrincipalID
		allowed := append([]string(nil), v.actor.APIKeyCeiling...)
		res.Method = identity.MethodAPIKey
		res.Assurances = []string{"apikey:" + keyID}
		res.Delegation = &identity.KeyDelegation{
			ID:    keyID,
			Scope: v.target,
			Check: func(_ context.Context, permission string) error {
				if slices.Contains(allowed, permission) {
					return nil
				}
				return scope.ErrDenied
			},
		}
	}
	return res, nil
}

func (h *Harness) seedActorGrants(ctx context.Context, actor ActorSpec, ref scope.ScopeRef) error {
	principal := scope.PrincipalRef{Kind: actor.PrincipalKind, ID: actor.PrincipalID}
	for _, roleName := range actor.Roles {
		if _, err := h.store.GetRole(ctx, ref, roleName); errors.Is(err, policy.ErrNotFound) {
			if _, err := h.store.CreateRole(ctx, policy.Role{
				Scope: ref,
				ID:    roleName,
				Name:  roleName,
			}); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := h.store.AssignRole(ctx, policy.RoleAssignment{
			Scope:     ref,
			Principal: principal,
			RoleID:    roleName,
		}); err != nil {
			return err
		}
	}
	pk := policy.PrincipalKey(principal)
	for _, perm := range actor.Grants {
		if err := h.store.SetGrant(ctx, policy.Grant{
			Scope:       ref,
			Provider:    policy.ProviderUser,
			ProviderKey: pk,
			Permission:  perm,
			Decision:    policy.Allow,
		}); err != nil {
			return err
		}
	}
	for _, perm := range actor.Denies {
		if err := h.store.SetGrant(ctx, policy.Grant{
			Scope:       ref,
			Provider:    policy.ProviderUser,
			ProviderKey: pk,
			Permission:  perm,
			Decision:    policy.Deny,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ContextAs installs actor through the real identity.Pipeline, seeds its grants,
// denies, and roles in GrantStore, and binds the actor's exact ScopeRef through
// scope.Registry.
func (h *Harness) ContextAs(t testing.TB, actor ActorSpec) context.Context {
	t.Helper()
	ctx, err := h.contextAs(t.Context(), actor)
	if err != nil {
		t.Fatalf("pangolintest: ContextAs: %v", err)
	}
	return ctx
}

func (h *Harness) contextAs(base context.Context, actor ActorSpec) (context.Context, error) {
	actor, ref := normalizeActor(actor)
	if actor.PrincipalKind == scope.PrincipalAnonymous {
		anonCtx, err := identity.WithAnonymous(base, actor.TenantID)
		if err != nil {
			return nil, err
		}
		return h.scopeReg.Bind(anonCtx, ref)
	}
	if err := h.seedActorGrants(base, actor, ref); err != nil {
		return nil, err
	}
	kind := identity.BearerKind
	if actor.APIKeyCeiling != nil {
		kind = identity.APIKeyKind
	}
	pipe, err := identity.NewPipeline(actorVerifier{kind: kind, actor: actor, target: ref})
	if err != nil {
		return nil, err
	}
	authCtx, err := pipe.AuthenticateCredential(base, identity.Credential{
		Kind:  kind,
		Value: "tok-" + actor.PrincipalID,
	})
	if err != nil {
		return nil, err
	}
	return h.scopeReg.Bind(authCtx, ref)
}

// BearerFor seeds actor's grants and registers a bearer token usable with
// Harness.Endpoints and Harness.CallHTTP.
func (h *Harness) BearerFor(t testing.TB, actor ActorSpec) string {
	t.Helper()
	actor, ref := normalizeActor(actor)
	if actor.PrincipalKind != scope.PrincipalAnonymous {
		if err := h.seedActorGrants(t.Context(), actor, ref); err != nil {
			t.Fatalf("pangolintest: BearerFor seed grants: %v", err)
		}
	}
	tok := "pt_" + rand.Text()
	h.mu.Lock()
	h.tokens[tok] = actor
	h.mu.Unlock()
	return tok
}

// Endpoints constructs a real *transport/http.Endpoints wired to this harness's
// UOW manager, authentication pipeline, scope registry, and GrantAuthorizer.
func (h *Harness) Endpoints(cfgOverrides ...func(*phttp.EndpointConfig)) (*phttp.Endpoints, error) {
	cfg := phttp.EndpointConfig{
		Timeout:      defaultTestTimeout,
		MaxBodyBytes: defaultMaxBodyBytes,
		Manager:      h.uow,
		AuthenticateCredential: func(ctx context.Context, cred identity.Credential) (context.Context, error) {
			h.mu.Lock()
			actor, ok := h.tokens[cred.Value]
			h.mu.Unlock()
			if !ok {
				return nil, identity.ErrUnauthenticated
			}
			actor, ref := normalizeActor(actor)
			kind := identity.BearerKind
			if actor.APIKeyCeiling != nil {
				kind = identity.APIKeyKind
			}
			pipe, err := identity.NewPipeline(actorVerifier{kind: kind, actor: actor, target: ref})
			if err != nil {
				return nil, err
			}
			return pipe.AuthenticateCredential(ctx, identity.Credential{Kind: kind, Value: cred.Value})
		},
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			_, _, ok := identity.Identity(ctx)
			if !ok {
				return nil, identity.ErrUnauthenticated
			}
			return ctx, nil
		},
		ResolveScope: func(ctx context.Context, r *http.Request) (context.Context, error) {
			p, tenant, ok := identity.Identity(ctx)
			if !ok {
				return nil, identity.ErrUnauthenticated
			}
			ref := scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
			if kind := strings.TrimSpace(r.Header.Get("X-Scope-Kind")); kind != "" {
				ref.Kind = kind
			}
			if id := strings.TrimSpace(r.Header.Get("X-Scope-ID")); id != "" {
				ref.ID = id
			}
			if p.Kind != scope.PrincipalAnonymous && r.Header.Get("X-Scope-Kind") == "" && r.Header.Get("X-Scope-ID") == "" {
				if tok := extractBearerValue(r); tok != "" {
					h.mu.Lock()
					actor, exists := h.tokens[tok]
					h.mu.Unlock()
					if exists {
						_, ref = normalizeActor(actor)
					}
				}
			}
			return h.scopeReg.Bind(ctx, ref)
		},
		Authorize: h.authz.Authorize,
	}
	for _, fn := range cfgOverrides {
		if fn != nil {
			fn(&cfg)
		}
	}
	return phttp.NewEndpoints(cfg)
}

func extractBearerValue(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	scheme, val, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(val)
}

// CallHTTP dispatches an HTTP request against handler via httptest.ResponseRecorder
// and decodes RFC 9457 Problem Details when returned.
func (h *Harness) CallHTTP(t testing.TB, handler http.Handler, method, target string, body any, headers ...http.Header) *HTTPResponse {
	t.Helper()
	if handler == nil {
		t.Fatal("pangolintest: CallHTTP nil handler")
	}
	var reader io.Reader
	var isJSON bool
	switch v := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(v)
	case string:
		reader = strings.NewReader(v)
	case io.Reader:
		reader = v
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("pangolintest: CallHTTP marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
		isJSON = true
	}
	req := httptest.NewRequest(method, target, reader)
	req = req.WithContext(t.Context())
	if isJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, hdr := range headers {
		for k, vals := range hdr {
			for _, val := range vals {
				req.Header.Add(k, val)
			}
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	respBody := rec.Body.Bytes()
	resp := &HTTPResponse{
		StatusCode: rec.Code,
		Header:     rec.Header().Clone(),
		Body:       respBody,
	}
	if strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "application/problem+json") && len(respBody) > 0 {
		var prob phttp.Problem
		if err := json.Unmarshal(respBody, &prob); err == nil {
			resp.Problem = &prob
		}
	}
	return resp
}

// AuditRecords returns all persisted rows in pangolin_audit.records ordered by
// timestamp then id.
func (h *Harness) AuditRecords(t testing.TB) []AuditEntry {
	t.Helper()
	if h.sqlDB == nil {
		t.Fatal("pangolintest: AuditRecords requires a SQL database")
	}
	tbl := h.dialect.Table("pangolin_audit", "records")
	rows, err := h.sqlDB.QueryContext(t.Context(),
		fmt.Sprintf("SELECT id, tenant_id, scope_kind, scope_id, principal_kind, principal_id, action, resource, result, trace, duration_ns, at FROM %s ORDER BY at ASC, id ASC", tbl))
	if err != nil {
		t.Fatalf("pangolintest: query audit records: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var durNS int64
		if err := rows.Scan(&e.ID, &e.TenantID, &e.ScopeKind, &e.ScopeID, &e.PrincipalKind, &e.PrincipalID, &e.Action, &e.Resource, &e.Result, &e.Trace, &durNS, &e.At); err != nil {
			t.Fatalf("pangolintest: scan audit record: %v", err)
		}
		e.Duration = time.Duration(durNS)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("pangolintest: audit rows err: %v", err)
	}
	return out
}

// OutboxEnvelopes returns all persisted integration event envelopes from
// pangolin_events.outbox ordered by created_at then event_id.
func (h *Harness) OutboxEnvelopes(t testing.TB) []distributed.Envelope {
	t.Helper()
	if h.sqlDB == nil {
		t.Fatal("pangolintest: OutboxEnvelopes requires a SQL database")
	}
	tbl := h.dialect.Table("pangolin_events", "outbox")
	rows, err := h.sqlDB.QueryContext(t.Context(),
		fmt.Sprintf("SELECT envelope FROM %s ORDER BY created_at ASC, event_id ASC", tbl))
	if err != nil {
		t.Fatalf("pangolintest: query outbox envelopes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []distributed.Envelope
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatalf("pangolintest: scan outbox envelope: %v", err)
		}
		var env distributed.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("pangolintest: unmarshal outbox envelope: %v", err)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("pangolintest: outbox rows err: %v", err)
	}
	return out
}
