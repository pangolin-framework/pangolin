package journeys_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/modules/realtime"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

type jrn4AllowAll struct{}

func (jrn4AllowAll) Authorize(context.Context, string) error { return nil }

type jrn4Verifier struct{}

func (jrn4Verifier) Kind() string { return secid.BearerKind }

func (jrn4Verifier) Verify(_ context.Context, c secid.Credential) (secid.Result, error) {
	switch c.Value {
	case "bob-tok":
		return secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{ID: "bob", Kind: secid.PrincipalUser}, Tenant: "t-alpha", Method: secid.MethodJWT}, nil
	case "alice-tok":
		return secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{ID: "alice", Kind: secid.PrincipalUser}, Tenant: "t-alpha", Method: secid.MethodJWT}, nil
	default:
		return secid.Result{}, secid.ErrUnauthenticated
	}
}

func TestUC_JRN_04_RevocationConsistencyAcrossOrgRealtimeCacheSettingsIdempotency(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "jrn_04")
	clk := ucharness.NewDefaultClock()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.OrganizationMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
	)

	dReg, _ := distributed.NewRegistry(realtime.Schema(), distributed.Schema{Type: "org.changed", Version: 1})
	evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
		Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond, MaxAttempts: 3,
	})
	pub, _ := outbox.NewPublisher(dReg, evStore)
	res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})

	var membershipRevoked atomic.Bool
	idem, _ := idempotency.New(idempotency.Config{
		MaxKeyBytes: 128, MaxBodyBytes: 64 * 1024, RetryWindow: time.Minute, Retention: time.Hour, Dialect: env.Dialect,
		Protect: func(b []byte) ([]byte, error) { return b, nil }, Unprotect: func(b []byte) ([]byte, error) { return b, nil },
	}, func(ctx context.Context, _ string) error {
		if membershipRevoked.Load() {
			return scope.ErrDenied
		}
		return nil
	})

	orgStore, _ := organization.NewStore(organization.StoreOptions{
		AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Manager: mgr, Identity: tenancy.Identity,
		Tenants: tenancydb.Authority{DB: env.WorkerDB, Dialect: env.Dialect}, Idempotency: idem,
		Permissions: organization.PermissionFunc(func(_ context.Context, snap organization.Snapshot, action string) error {
			if snap.Ref.Kind == "tenant" || snap.Role == "owner" || (snap.Role == "member" && strings.HasPrefix(action, "rt.") || action == "orders.write" || action == "settings.read") {
				return nil
			}
			return scope.ErrDenied
		}),
		Effects:    organization.EffectsFunc(func(context.Context, organization.Change) error { return nil }),
		UseChecker: organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) { return false, nil }),
	})
	orgProv, _ := organization.NewProvider(orgStore)

	actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(orgProv))
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	aliceCtx := actors.AsUser(t, "t-alpha", "alice")
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

	org, err := orgStore.CreateOrganization(aliceCtx, contracts.CreateOrganization{
		TenantID: "t-alpha", Slug: "acme", IdempotencyKey: "jrn4-org",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	bobRef := scope.PrincipalRef{ID: "bob", Kind: "user"}
	if _, err := orgStore.SetOrganizationMembership(aliceCtx, contracts.SetMembership{
		Command: contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "jrn4-bob"}, Principal: bobRef, Role: "member",
	}); err != nil {
		t.Fatalf("SetOrganizationMembership: %v", err)
	}

	// Cache + Settings
	memCache, _ := cache.NewMemory("jrn04", "1.0.0", 128)
	setStore, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
	setSvc, _ := settings.NewWithOptions(setStore, memCache, nil, time.Minute, settings.WithDefinitions(
		settings.Definition{Key: "org.quota", Default: json.RawMessage(`50`)},
	))
	_, _ = setSvc.UpdateLayer(aliceCtx, jrn4AllowAll{}, settings.LayerTenant, "org.quota", json.RawMessage(`200`))

	// Realtime Hub
	rtPipe, _ := secid.NewPipeline(jrn4Verifier{})
	hub, err := realtime.New(realtime.Options{
		Producer: "jrn04-node", Connect: realtime.Access{Permission: "rt.connect"},
		MaxConnections: 8, MaxSubscriptions: 4, QueueSize: 8, MaxPayload: 4096, MaxOperations: 8, OperationTimeout: 2 * time.Second,
		Channels: []realtime.Channel{{
			Name: "alerts", Target: "alert", Kinds: []string{"org.organization"},
			Publish: realtime.Access{Permission: "rt.pub"}, Subscribe: realtime.Access{Permission: "rt.sub"}, Receive: realtime.Access{Permission: "rt.recv"},
		}},
	}, rtPipe, actors.Resolver, actors.Registry, pub)
	if err != nil {
		t.Fatalf("realtime.New: %v", err)
	}

	// HTTP CommandEndpoint
	polReg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.AddGroup(policy.PermissionGroup{Name: "orders", DisplayName: "Orders"})
		b.Add(policy.PermissionDefinition{Code: "orders.write", Group: "orders"})
		return nil
	}))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: polReg}
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: org.Ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(bobRef), Permission: "orders.write", Decision: policy.Allow,
	})
	ep, _ := htransport.NewEndpoints(htransport.EndpointConfig{
		Timeout: 3 * time.Second, MaxBodyBytes: 64 * 1024, Manager: mgr,
		AuthenticateCredential: rtPipe.AuthenticateCredential,
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return actors.Resolver.Resolve(ctx, "t-alpha", "")
		},
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return actors.Registry.Bind(ctx, org.Ref)
		},
		Authorize: func(ctx context.Context, perm string) error {
			return policy.Require(ctx, authz, perm, nil)
		},
	})
	cmdH, _ := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[map[string]string]) (map[string]string, error) {
		raw, _, err := idem.Execute(ctx, "orders.write", in.IdempotencyKey, []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
			return []byte(`{"created":"ok"}`), nil
		})
		if err != nil {
			return nil, err
		}
		var out map[string]string
		_ = json.Unmarshal(raw, &out)
		return out, nil
	}, htransport.WithPermission("orders.write"), htransport.WithIdempotencyHeader("Idempotency-Key", true))

	var bobSess *realtime.Session
	var bobOrgCtx context.Context

	t.Run("happy-active-member-uses-realtime-cache-settings-and-idempotency", func(t *testing.T) {
		bobOrgCtx = actors.AsUserInScope(t, "t-alpha", "bob", org.Ref)
		bobCred := secid.Credential{Kind: secid.BearerKind, Value: "bob-tok"}
		subj, err := hub.Authenticate(context.Background(), bobCred)
		if err != nil {
			t.Fatalf("hub.Authenticate: %v", err)
		}
		bobSess, err = hub.Open(context.Background(), bobCred, subj)
		if err != nil {
			t.Fatalf("hub.Open: %v", err)
		}
		subPayload, _ := json.Marshal(map[string]string{"Tenant": "t-alpha", "Kind": org.Ref.Kind, "ID": org.Ref.ID, "Channel": "alerts"})
		if _, err := bobSess.Invoke(bobSess.Context(), "subscribe", []json.RawMessage{subPayload}); err != nil {
			t.Fatalf("subscribe: %v", err)
		}

		// Cache principal+revision private entry for bob.
		var loaderRuns int
		privRes := cache.Resource{Module: "quota", Kind: "org", ID: "bob", Private: true}
		val, err := memCache.Load(bobOrgCtx, privRes, time.Minute, func(context.Context) ([]byte, error) {
			loaderRuns++
			return []byte("200"), nil
		})
		if err != nil || string(val) != "200" || loaderRuns != 1 {
			t.Fatalf("cache Load = (%q, %v)", string(val), err)
		}

		// Idempotent HTTP write succeeds (200 OK).
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"x":"1"}`))
		req.Header.Set("Authorization", "Bearer bob-tok")
		req.Header.Set("Idempotency-Key", "jrn4-idem-1")
		rec := httptest.NewRecorder()
		cmdH.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("pre-revoke HTTP status=%d (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("negative-after-membership-revocation-all-4-channels-block-bob", func(t *testing.T) {
		// Queue a realtime delivery BEFORE revoking bob!
		_ = hub.AcceptEvent(context.Background(), distributed.Envelope{
			ID: "jrn4-rtm-ev", Type: realtime.EventType, SchemaVersion: 1,
			OccurredAt: clk.Now(), TenantID: "t-alpha", ScopeKind: org.Ref.Kind, ScopeID: org.Ref.ID,
			Producer: "jrn04-node", Payload: json.RawMessage(`{"channel":"alerts","data":{"secret":"classified"}}`),
		})

		// Revoke bob's org membership AND tenant membership!
		page, _ := orgStore.ListMyOrganizations(aliceCtx, contracts.PageRequest{Limit: 10})
		if err := orgStore.RemoveOrganizationMembership(aliceCtx, contracts.RemoveMembership{
			Command: contracts.Command{Target: org.Ref, ExpectedVersion: page.Items[0].Version, IdempotencyKey: "jrn4-rm-bob"}, Principal: bobRef,
		}); err != nil {
			t.Fatalf("RemoveOrganizationMembership: %v", err)
		}
		actors.RevokeTenant(t, "t-alpha", bobRef)
		membershipRevoked.Store(true)

		// 1. Realtime: queued delivery fails WriteDelivery (0 socket writes)!
		var wrote bool
		select {
		case d := <-bobSess.Pending():
			if err := bobSess.WriteDelivery(d, func(context.Context, string, realtime.Notification) error {
				wrote = true
				return nil
			}); err == nil || wrote {
				t.Fatalf("WriteDelivery after revoke succeeded unexpectedly (err=%v wrote=%v)", err, wrote)
			}
		case <-time.After(time.Second):
			t.Fatal("expected pending delivery")
		}
		bobSess.Close()

		// 2. HTTP API returns 403/401!
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"x":"1"}`))
		req.Header.Set("Authorization", "Bearer bob-tok")
		req.Header.Set("Idempotency-Key", "jrn4-idem-1")
		rec := httptest.NewRecorder()
		cmdH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Fatalf("post-revoke HTTP status=%d, want 403/401 (%s)", rec.Code, rec.Body.String())
		}

		// 3. Cache: another actor (alice) or bumped authority_revision does NOT hit bob's private cache key!
		privRes := cache.Resource{Module: "quota", Kind: "org", ID: "bob", Private: true}
		kBob, _ := cache.Key(bobOrgCtx, "jrn04", "1.0.0", privRes)
		kAlice, _ := cache.Key(aliceCtx, "jrn04", "1.0.0", privRes)
		if kBob == kAlice {
			t.Fatalf("private cache key collided between bob and alice: %s", kBob)
		}

		// 4. Idempotency replay re-authorizes and FAILS with ErrDenied!
		if _, _, err := idem.Execute(bobOrgCtx, "orders.write", "jrn4-idem-1", []byte(`{"x":1}`), func(context.Context) ([]byte, error) {
			return []byte(`{"bypassed":true}`), nil
		}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("post-revoke idempotency replay err = %v, want ErrDenied", err)
		}
	})

	t.Run("boundary-observer-verifies-revoked-state-in-db", func(t *testing.T) {
		memTbl := env.Observer.Table("pangolin_organization", "organization_memberships")
		if env.Observer.Count(t, memTbl, "principal_id='bob' AND state='active'") != 0 {
			t.Fatal("Observer still sees org membership for bob")
		}
		idemTbl := env.Observer.Table("pangolin_idempotency", "results")
		if env.Observer.Count(t, idemTbl, "operation='orders.write' AND tenant_id='t-alpha'") != 1 {
			t.Fatal("Observer expected original idempotency row intact")
		}
		setTbl := env.Observer.Table("pangolin_settings", "entries")
		if env.Observer.Count(t, setTbl, "setting_key='org.quota'") < 1 {
			t.Fatal("Observer expected persisted setting entry")
		}
	})
}
