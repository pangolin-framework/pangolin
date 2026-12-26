package pangolintest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/events/distributed"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/pangolintest"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

type sampleModule struct {
	started   bool
	stopped   bool
	cacheOpts kcache.Options
}

func (m *sampleModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "sample"}
}

func (m *sampleModule) Start(ctx context.Context, rt module.Runtime) error {
	m.started = true
	opts, err := di.ResolveCacheOptions(ctx, rt.Services())
	if err != nil {
		return err
	}
	m.cacheOpts = opts
	return nil
}

func (m *sampleModule) Stop(context.Context) error {
	m.stopped = true
	return nil
}

func TestHarnessCoreFlows(t *testing.T) {
	migFS := fstest.MapFS{
		"items/5000001_items.sql": {Data: []byte(`-- +goose Up
CREATE TABLE items (
	id TEXT PRIMARY KEY,
	tenant_id TEXT NOT NULL,
	title TEXT NOT NULL
);
-- +goose Down
DROP TABLE items;
`)},
	}
	clk := clock.NewFake(time.Date(2027, 2, 3, 4, 5, 6, 0, time.UTC))
	uids := uid.NewSequentialFake(42)
	mod := &sampleModule{}

	h := pangolintest.New(t, pangolintest.Options{
		Modules:     []any{mod},
		MigrationFS: migFS,
		Migrations:  []migration.ModuleMigrations{{Module: "items", DependsOn: []string{"tenancy"}, Directory: "items"}},
		Permissions: []policy.PermissionDefinition{
			{Code: "items.read", Group: "items"},
			{Code: "items.write", Group: "items"},
		},
		Clock: clk,
		UID:   uids,
	})

	if h.Clock() != clk || h.UID() != uids || h.DB() == nil || h.Host() == nil || h.PermissionRegistry() == nil || h.GrantStore() == nil || h.ScopeRegistry() == nil {
		t.Fatal("expected all harness accessors to be non-nil")
	}
	if !mod.started {
		t.Fatal("expected root module to be started")
	}
	if mod.cacheOpts.KeyPrefix != "pg" {
		t.Fatalf("expected default cache KeyPrefix \"pg\", got %q", mod.cacheOpts.KeyPrefix)
	}
	if mod.cacheOpts.MemoryCapacity != kcache.DefaultOptions().MemoryCapacity {
		t.Fatalf("expected default cache MemoryCapacity %d, got %d", kcache.DefaultOptions().MemoryCapacity, mod.cacheOpts.MemoryCapacity)
	}

	// Deterministic UID and Clock.
	id1, err := h.UID().NewUUID()
	if err != nil {
		t.Fatalf("NewUUID: %v", err)
	}
	if id1 == uid.Nil || h.Clock().Now().Year() != 2027 {
		t.Fatalf("unexpected id=%s now=%s", id1, h.Clock().Now())
	}

	// Permission grant, explicit deny, role, and API key ceiling.
	writerCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "alice",
		TenantID:    "t1",
		Roles:       []string{"editor"},
		Grants:      []string{"items.write", "items.read"},
	})
	if err := h.Authorizer().Authorize(writerCtx, "items.write"); err != nil {
		t.Fatalf("expected items.write allowed: %v", err)
	}
	if err := h.ScopeRegistry().Authorize(writerCtx, "items.write"); err != nil {
		t.Fatalf("expected ScopeRegistry.Authorize items.write allowed: %v", err)
	}
	// Re-bind reusing already-created role and default non-tenant ScopeID.
	_ = h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "alice",
		TenantID:    "t1",
		Roles:       []string{"editor"},
	})
	_ = h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "eve",
		TenantID:    "t1",
		ScopeKind:   "org.enterprise",
	})
	if err := h.Authorizer().Authorize(writerCtx, "items.unknown"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected undefined permission denied, got %v", err)
	}

	deniedCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "bob",
		TenantID:    "t1",
		Grants:      []string{"items.write"},
		Denies:      []string{"items.write"},
	})
	if err := h.Authorizer().Authorize(deniedCtx, "items.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected explicit deny, got %v", err)
	}

	keyCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID:   "carol",
		TenantID:      "t1",
		Grants:        []string{"items.read", "items.write"},
		APIKeyCeiling: []string{"items.read"},
	})
	if err := h.Authorizer().Authorize(keyCtx, "items.read"); err != nil {
		t.Fatalf("expected items.read within API key ceiling: %v", err)
	}
	if err := h.Authorizer().Authorize(keyCtx, "items.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected items.write blocked by API key ceiling, got %v", err)
	}

	// Tenant-level explicit deny cascades to org.enterprise (GovernanceOnly).
	orgCtx := h.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "dave",
		TenantID:    "t1",
		ScopeKind:   "org.enterprise",
		ScopeID:     "e1",
		Grants:      []string{"items.write"},
	})
	if err := h.GrantStore().SetGrant(t.Context(), policy.Grant{
		Scope:       scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Provider:    policy.ProviderTenant,
		ProviderKey: "t1",
		Permission:  "items.write",
		Decision:    policy.Deny,
	}); err != nil {
		t.Fatalf("SetGrant tenant deny: %v", err)
	}
	if err := h.Authorizer().Authorize(orgCtx, "items.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected tenant GovernanceOnly deny to cascade, got %v", err)
	}

	// UOW commit + audit record + outbox envelope vs rollback.
	rec := audit.Recorder{Dialect: h.Dialect(), Clock: h.Clock()}
	if err := application.Command(writerCtx, h.UOW(), func(ctx context.Context) error {
		ex, err := database.Current(ctx)
		if err != nil {
			return err
		}
		if _, err := ex.Exec(ctx, "INSERT INTO items(id, tenant_id, title) VALUES(?, ?, ?)", id1.String(), "t1", "committed"); err != nil {
			return err
		}
		if err := rec.Record(ctx, audit.Record{
			Action:   "items.create",
			Resource: id1.String(),
			Result:   "ok",
			Trace:    "tr-1",
			Duration: 5 * time.Millisecond,
		}); err != nil {
			return err
		}
		env, err := distributed.NewEnvelope(ctx, "items", "items.created", 1, map[string]string{"id": id1.String()}, distributed.WithClock(h.Clock()))
		if err != nil {
			return err
		}
		raw, err := json.Marshal(env)
		if err != nil {
			return err
		}
		_, err = ex.Exec(ctx, "INSERT INTO "+h.Dialect().Table("pangolin_events", "outbox")+"(event_id, tenant_id, scope_kind, scope_id, envelope, next_attempt_at, created_at) VALUES(?, ?, ?, ?, ?, ?, ?)",
			env.ID, env.TenantID, env.ScopeKind, env.ScopeID, raw, h.Clock().Now().Format(time.RFC3339Nano), h.Clock().Now().Format(time.RFC3339Nano))
		return err
	}); err != nil {
		t.Fatalf("commit command: %v", err)
	}

	// Rollback leaves zero extra rows.
	wantErr := errors.New("boom")
	err = application.Command(writerCtx, h.UOW(), func(ctx context.Context) error {
		ex, err := database.Current(ctx)
		if err != nil {
			return err
		}
		if _, err := ex.Exec(ctx, "INSERT INTO items(id, tenant_id, title) VALUES(?, ?, ?)", "rolled-back", "t1", "nope"); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected rollback error, got %v", err)
	}

	var count int
	if err := application.Query(writerCtx, h.UOW(), func(ctx context.Context) error {
		ex, err := database.Current(ctx)
		if err != nil {
			return err
		}
		return ex.QueryRow(ctx, "SELECT COUNT(*) FROM items").Scan(&count)
	}); err != nil {
		t.Fatalf("query items: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 committed item, got %d", count)
	}

	audits := h.AuditRecords(t)
	if len(audits) != 1 || audits[0].Action != "items.create" || audits[0].PrincipalID != "alice" {
		t.Fatalf("unexpected audit records: %+v", audits)
	}
	envelopes := h.OutboxEnvelopes(t)
	if len(envelopes) != 1 || envelopes[0].Type != "items.created" || envelopes[0].TenantID != "t1" {
		t.Fatalf("unexpected outbox envelopes: %+v", envelopes)
	}
}

func TestHarnessHTTPAndProblemParsing(t *testing.T) {
	h := pangolintest.New(t, pangolintest.Options{})
	ep, err := h.Endpoints()
	if err != nil {
		t.Fatalf("Endpoints: %v", err)
	}
	type createReq struct {
		Name string `json:"name"`
	}
	type createRes struct {
		Echo string `json:"echo"`
	}
	handler, err := phttp.CommandEndpoint(ep, func(_ context.Context, in phttp.Input[createReq]) (createRes, error) {
		return createRes{Echo: in.Body.Name}, nil
	}, phttp.WithPermission("items.write"))
	if err != nil {
		t.Fatalf("CommandEndpoint: %v", err)
	}

	// Unauthenticated -> 401 RFC 9457 Problem.
	unauth := h.CallHTTP(t, handler, http.MethodPost, "/items", createReq{Name: "x"})
	if unauth.StatusCode != http.StatusUnauthorized || unauth.Problem == nil || unauth.Problem.Code == "" {
		t.Fatalf("expected 401 problem, got status=%d problem=%+v body=%s", unauth.StatusCode, unauth.Problem, string(unauth.Body))
	}

	// Authenticated with grant -> 200 JSON.
	tok := h.BearerFor(t, pangolintest.ActorSpec{
		PrincipalID: "alice",
		TenantID:    "t2",
		Grants:      []string{"items.write"},
	})
	hdr := http.Header{"Authorization": {"Bearer " + tok}}
	okResp := h.CallHTTP(t, handler, http.MethodPost, "/items", createReq{Name: "hello"}, hdr)
	if okResp.StatusCode != http.StatusOK || string(okResp.Body) != `{"echo":"hello"}` {
		t.Fatalf("expected 200 echo, got status=%d body=%s", okResp.StatusCode, string(okResp.Body))
	}
	// Override Endpoints config + explicit X-Scope-Kind / X-Scope-ID headers.
	epCustom, err := h.Endpoints(func(c *phttp.EndpointConfig) { c.MaxBodyBytes = 2 << 20 })
	if err != nil {
		t.Fatalf("Endpoints override: %v", err)
	}
	customH, err := phttp.CommandEndpoint(epCustom, func(_ context.Context, in phttp.Input[createReq]) (createRes, error) {
		return createRes{Echo: in.Body.Name}, nil
	}, phttp.WithPermission("items.write"))
	if err != nil {
		t.Fatalf("customH: %v", err)
	}
	orgTok := h.BearerFor(t, pangolintest.ActorSpec{
		PrincipalID: "orgu",
		TenantID:    "t2",
		ScopeKind:   "org.organization",
		ScopeID:     "o1",
		Grants:      []string{"items.write"},
	})
	orgResp := h.CallHTTP(t, customH, http.MethodPost, "/items", createReq{Name: "org"}, http.Header{
		"Authorization": {"Bearer " + orgTok},
		"X-Scope-Kind":  {"org.organization"},
		"X-Scope-ID":    {"o1"},
	})
	if orgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 org scoped, got %d %s", orgResp.StatusCode, string(orgResp.Body))
	}

	// Anonymous read-only endpoint.
	anonHandler, err := phttp.QueryEndpoint(ep, func(_ context.Context, _ phttp.QueryInput) (createRes, error) {
		return createRes{Echo: "public"}, nil
	}, phttp.WithEntry(func(context.Context) error { return nil }), phttp.WithAnonymousAllowed(func(*http.Request) (string, error) {
		return "t2", nil
	}))
	if err != nil {
		t.Fatalf("QueryEndpoint anon: %v", err)
	}
	anonResp := h.CallHTTP(t, anonHandler, http.MethodGet, "/public", nil)
	if anonResp.StatusCode != http.StatusOK || string(anonResp.Body) != `{"echo":"public"}` {
		t.Fatalf("expected 200 public, got status=%d body=%s", anonResp.StatusCode, string(anonResp.Body))
	}

	// API key BearerFor rejected when permission outside ceiling.
	keyTok := h.BearerFor(t, pangolintest.ActorSpec{
		PrincipalID:   "svc",
		TenantID:      "t2",
		Grants:        []string{"items.write"},
		APIKeyCeiling: []string{"items.read"},
	})
	forb := h.CallHTTP(t, handler, http.MethodPost, "/items", createReq{Name: "x"}, http.Header{"Authorization": {"Bearer " + keyTok}})
	if forb.StatusCode != http.StatusForbidden || forb.Problem == nil {
		t.Fatalf("expected 403 problem, got status=%d problem=%+v", forb.StatusCode, forb.Problem)
	}
}

func TestHarnessCustomDBAndScopeKinds(t *testing.T) {
	opened, err := sqlite.Open(sqlite.Config{
		Path:   t.TempDir() + "/custom.db",
		Key:    "custom",
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = opened.Pool().Close() }()

	h1 := pangolintest.New(t, pangolintest.Options{SQLDB: opened.Pool()})
	if h1.Dialect().Engine != database.EngineSQLite {
		t.Fatalf("unexpected engine: %s", h1.Dialect().Engine)
	}

	customProv := &customKindProvider{}
	h2 := pangolintest.New(t, pangolintest.Options{
		Database: opened,
		ScopeKinds: []scope.KindRegistration{
			{Kind: "dept", Provider: customProv},
		},
	})
	ctx := h2.ContextAs(t, pangolintest.ActorSpec{
		PrincipalID: "u1",
		TenantID:    "t1",
		ScopeKind:   "dept",
		ScopeID:     "d1",
	})
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.Kind != "dept" || b.Ref.ID != "d1" {
		t.Fatalf("unexpected scope binding: ok=%v ref=%+v", ok, b.Ref)
	}
	// ContextAs anonymous path.
	anonCtx := h2.ContextAs(t, pangolintest.ActorSpec{
		PrincipalKind: scope.PrincipalAnonymous,
		TenantID:      "t1",
	})
	if ab, ok := scope.Current(anonCtx); !ok || ab.Principal.Kind != scope.PrincipalAnonymous {
		t.Fatalf("expected anonymous binding, got ok=%v principal=%+v", ok, ab.Principal)
	}
	// CallHTTP string and []byte bodies.
	echoHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	if resp := h2.CallHTTP(t, echoHandler, http.MethodPost, "/raw", "abc"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
	if resp := h2.CallHTTP(t, echoHandler, http.MethodPost, "/raw", []byte("xyz")); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
	if resp := h2.CallHTTP(t, echoHandler, http.MethodPost, "/raw", bytes.NewReader([]byte("rdr"))); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
	// Default empty Options{} uses SentinelTime and sequential UID, empty ActorSpec defaults cleanly.
	defH := pangolintest.New(t, pangolintest.Options{})
	if !defH.Clock().Now().Equal(clock.SentinelTime) {
		t.Fatalf("expected SentinelTime, got %s", defH.Clock().Now())
	}
	if audits := defH.AuditRecords(t); len(audits) != 0 {
		t.Fatalf("expected 0 audits, got %d", len(audits))
	}
	if envs := defH.OutboxEnvelopes(t); len(envs) != 0 {
		t.Fatalf("expected 0 envelopes, got %d", len(envs))
	}
	defCtx := defH.ContextAs(t, pangolintest.ActorSpec{})
	if b, ok := scope.Current(defCtx); !ok || b.Principal.ID != "u-test" || b.Ref.TenantID != "t-test" {
		t.Fatalf("unexpected default actor binding: ok=%v b=%+v", ok, b)
	}
	// Invalid bearer token returns 401; non-user/service principal fails scope Bind; ScopeKinds overrides built-in.
	ep, err := defH.Endpoints()
	if err != nil {
		t.Fatalf("defH.Endpoints: %v", err)
	}
	qh, err := phttp.QueryEndpoint(ep, func(_ context.Context, _ phttp.QueryInput) (string, error) {
		return "ok", nil
	}, phttp.WithPermission("items.read"))
	if err != nil {
		t.Fatalf("QueryEndpoint: %v", err)
	}
	badTokResp := defH.CallHTTP(t, qh, http.MethodGet, "/x", nil, http.Header{"Authorization": {"Bearer missing"}})
	if badTokResp.StatusCode != http.StatusUnauthorized || badTokResp.Problem == nil {
		t.Fatalf("expected 401 for unknown token, got %d %+v", badTokResp.StatusCode, badTokResp.Problem)
	}
	if _, err := defH.ScopeRegistry().Bind(defCtx, scope.ScopeRef{TenantID: "t-test", Kind: "org.enterprise", ID: "e1"}); err != nil {
		t.Fatalf("Bind org.enterprise: %v", err)
	}
	// Override built-in org.enterprise kind.
	overH := pangolintest.New(t, pangolintest.Options{
		ScopeKinds: []scope.KindRegistration{{Kind: "org.enterprise", Provider: &customEnterpriseProvider{}}},
	})
	if err := overH.ScopeRegistry().Require("org.enterprise", "tenant"); err != nil {
		t.Fatalf("expected overridden org.enterprise registered: %v", err)
	}
}

type customEnterpriseProvider struct{}

func (*customEnterpriseProvider) Kinds() []string { return []string{"org.enterprise"} }
func (*customEnterpriseProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "ent-1"}, nil
}
func (*customEnterpriseProvider) Authorize(context.Context, scope.ScopeBinding, string) error {
	return nil
}

type customKindProvider struct{}

func (*customKindProvider) Kinds() []string { return []string{"dept"} }
func (*customKindProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "dept-1"}, nil
}
func (*customKindProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type fatalCatchingTB struct {
	testing.TB
	mu     sync.Mutex
	failed bool
	msg    string
}

func (f *fatalCatchingTB) Helper() {}

func (f *fatalCatchingTB) Fatal(args ...any) {
	f.mu.Lock()
	f.failed = true
	f.msg = fmt.Sprint(args...)
	f.mu.Unlock()
	runtime.Goexit()
}

func (f *fatalCatchingTB) Fatalf(format string, args ...any) {
	f.mu.Lock()
	f.failed = true
	f.msg = fmt.Sprintf(format, args...)
	f.mu.Unlock()
	runtime.Goexit()
}

func expectFatal(t *testing.T, wantSubstr string, fn func(testing.TB)) {
	t.Helper()
	tb := &fatalCatchingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(tb)
	}()
	<-done
	tb.mu.Lock()
	failed, msg := tb.failed, tb.msg
	tb.mu.Unlock()
	if !failed {
		t.Fatalf("expected fatal containing %q, but function returned normally", wantSubstr)
	}
	if !strings.Contains(msg, wantSubstr) {
		t.Fatalf("expected fatal containing %q, got %q", wantSubstr, msg)
	}
}

type failingStartModule struct{}

func (*failingStartModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "failing"}
}

func (*failingStartModule) Start(context.Context, module.Runtime) error {
	return errors.New("start boom")
}

type noPoolResource struct {
	database.Resource
}

type deviceVerifier struct{}

func (deviceVerifier) Kind() string { return "device" }

func (deviceVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: "device", ID: "d1"},
		Tenant:    "t1",
		Method:    identity.MethodJWT,
	}, nil
}

func TestHarnessReachableEdgesAndCallerErrorGuards(t *testing.T) {
	// applyMigrations fallback when m.Directory is empty (uses m.Module).
	migFS := fstest.MapFS{
		"notes/5000001_notes.sql": {Data: []byte("-- +goose Up\nCREATE TABLE notes (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE notes;\n")},
	}
	h := pangolintest.New(t, pangolintest.Options{
		MigrationFS: migFS,
		Migrations:  []migration.ModuleMigrations{{Module: "notes", DependsOn: []string{"tenancy"}}},
	})

	// harnessScopeProvider.Resolve rejects non-user/service principals when reached directly;
	// identity.Pipeline itself already rejects non-user/service kinds fail-closed.
	pipe, err := identity.NewPipeline(deviceVerifier{})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	if _, err := pipe.AuthenticateCredential(t.Context(), identity.Credential{Kind: "device", Value: "tok"}); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated for device principal, got %v", err)
	}

	// extractBearerValue returns "" on non-Bearer Authorization header.
	ep, err := h.Endpoints()
	if err != nil {
		t.Fatalf("Endpoints: %v", err)
	}
	qh, err := phttp.QueryEndpoint(ep, func(_ context.Context, _ phttp.QueryInput) (string, error) {
		return "ok", nil
	}, phttp.WithPermission("notes.read"))
	if err != nil {
		t.Fatalf("QueryEndpoint: %v", err)
	}
	basicResp := h.CallHTTP(t, qh, http.MethodGet, "/notes", nil, http.Header{"Authorization": {"Basic abc"}})
	if basicResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for Basic auth header, got %d", basicResp.StatusCode)
	}

	// Caller-error guards on New, CallHTTP, ContextAs.
	expectFatal(t, "build permission registry", func(tb testing.TB) {
		pangolintest.New(tb, pangolintest.Options{
			Permissions: []policy.PermissionDefinition{{Code: ""}},
		})
	})
	expectFatal(t, "build scope registry", func(tb testing.TB) {
		pangolintest.New(tb, pangolintest.Options{
			ScopeKinds: []scope.KindRegistration{{Kind: ""}},
		})
	})
	expectFatal(t, "apply migrations", func(tb testing.TB) {
		pangolintest.New(tb, pangolintest.Options{
			MigrationFS: fstest.MapFS{"bad/5000001_bad.sql": {Data: []byte("-- +goose Up\nINVALID SQL;\n")}},
			Migrations:  []migration.ModuleMigrations{{Module: "bad", Directory: "bad"}},
		})
	})
	expectFatal(t, "start root modules", func(tb testing.TB) {
		pangolintest.New(tb, pangolintest.Options{
			Modules: []any{&failingStartModule{}},
		})
	})
	echoHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	expectFatal(t, "nil handler", func(tb testing.TB) {
		h.CallHTTP(tb, nil, http.MethodGet, "/", nil)
	})
	expectFatal(t, "marshal body", func(tb testing.TB) {
		h.CallHTTP(tb, echoHandler, http.MethodPost, "/", make(chan int))
	})
	expectFatal(t, "ContextAs", func(tb testing.TB) {
		h.ContextAs(tb, pangolintest.ActorSpec{TenantID: "t1", ScopeKind: "unregistered.kind", ScopeID: "x"})
	})

	// Database resource without Pool() *sql.DB fails AuditRecords / OutboxEnvelopes cleanly.
	opened, err := sqlite.Open(sqlite.Config{
		Path:    t.TempDir() + "/nopool.db",
		Key:     "nopool",
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = opened.Pool().Close() })
	noPoolH := pangolintest.New(t, pangolintest.Options{Database: noPoolResource{Resource: opened}})
	expectFatal(t, "requires a SQL database", func(tb testing.TB) {
		noPoolH.AuditRecords(tb)
	})
	expectFatal(t, "requires a SQL database", func(tb testing.TB) {
		noPoolH.OutboxEnvelopes(tb)
	})

	// Corrupt outbox JSON and dropped tables fail cleanly.
	badDB, err := sqlite.Open(sqlite.Config{
		Path:    t.TempDir() + "/corrupt.db",
		Key:     "corrupt",
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatalf("sqlite.Open corrupt: %v", err)
	}
	t.Cleanup(func() { _ = badDB.Pool().Close() })
	badH := pangolintest.New(t, pangolintest.Options{SQLDB: badDB.Pool()})
	outboxTbl := badH.Dialect().Table("pangolin_events", "outbox")
	auditTbl := badH.Dialect().Table("pangolin_audit", "records")
	if _, err := badDB.Pool().ExecContext(t.Context(),
		"INSERT INTO "+outboxTbl+"(event_id, tenant_id, scope_kind, scope_id, envelope, next_attempt_at, created_at) VALUES('e1', 't1', 'tenant', 't1', '{not-json', '2027-01-01T00:00:00Z', '2027-01-01T00:00:00Z')"); err != nil {
		t.Fatalf("insert corrupt outbox row: %v", err)
	}
	expectFatal(t, "unmarshal outbox envelope", func(tb testing.TB) {
		badH.OutboxEnvelopes(tb)
	})
	if _, err := badDB.Pool().ExecContext(t.Context(), "DROP TABLE "+auditTbl); err != nil {
		t.Fatalf("drop audit table: %v", err)
	}
	expectFatal(t, "query audit records", func(tb testing.TB) {
		badH.AuditRecords(tb)
	})
	if _, err := badDB.Pool().ExecContext(t.Context(), "DROP TABLE "+outboxTbl); err != nil {
		t.Fatalf("drop outbox table: %v", err)
	}
	expectFatal(t, "query outbox envelopes", func(tb testing.TB) {
		badH.OutboxEnvelopes(tb)
	})
}
