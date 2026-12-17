package journeys_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

func TestUC_JRN_01_SaaSOnboardingEndToEnd(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.AuditChainMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.OrganizationMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
			ucharness.IdentityMigration(env.Engine),
		)

		bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4})
		dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "org.changed", Version: 1})
		evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
			Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 3,
		})
		pub, _ := outbox.NewPublisher(dReg, evStore)
		res := &eventsdb.Resource{Base: env.Resource, Local: bus, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})

		idem, _ := idempotency.New(idempotency.Config{
			MaxKeyBytes: 128, MaxBodyBytes: 64 * 1024, RetryWindow: time.Minute, Retention: time.Hour, Dialect: env.Dialect,
			Protect: func(b []byte) ([]byte, error) { return b, nil }, Unprotect: func(b []byte) ([]byte, error) { return b, nil },
		}, func(context.Context, string) error { return nil })

		audMgr, err := audit.NewManager(env.AppDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		// The tenant-wide chain spans tenant and organization scopes; only the
		// worker role may read all of them (audit_records_worker_tenant_select).
		audChain, chainErr := audit.NewManager(env.WorkerDB, env.Dialect, audit.WithHashChain(true), audit.WithManagerClock(clk))
		if chainErr != nil {
			t.Fatalf("audit.NewManager(worker): %v", chainErr)
		}
		if err != nil {
			t.Fatalf("audit.NewManager: %v", err)
		}

		orgStore, err := organization.NewStore(organization.StoreOptions{
			AuthorityDB: env.WorkerDB,
			Dialect:     env.Dialect,
			Manager:     mgr,
			Identity:    tenancy.Identity,
			Tenants:     tenancydb.Authority{DB: env.WorkerDB, Dialect: env.Dialect},
			Idempotency: idem,
			Permissions: organization.PermissionFunc(func(_ context.Context, snap organization.Snapshot, action string) error {
				if snap.Ref.Kind == "tenant" || snap.Role == "owner" {
					return nil
				}
				if snap.Role == "member" && action == "project.create" {
					return nil
				}
				return scope.ErrDenied
			}),
			Effects: organization.EffectsFunc(func(ctx context.Context, ch organization.Change) error {
				if _, err := audMgr.Record(ctx, audit.Record{Action: ch.Action, Resource: ch.Target.Kind + ":" + ch.Target.ID, Result: "ok", Trace: "jrn01"}); err != nil {
					return err
				}
				ev, _ := distributed.NewEnvelope(ctx, "org", "org.changed", 1, map[string]string{"action": ch.Action})
				return pub.Publish(ctx, ev)
			}),
			UseChecker: organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) {
				return false, nil
			}),
		})
		if err != nil {
			t.Fatalf("organization.NewStore: %v", err)
		}
		orgProv, _ := organization.NewProvider(orgStore)

		idStore, storeErr := identitydb.NewStore(env.AppDB, env.Dialect)
		if storeErr != nil {
			t.Fatal(storeErr)
		}
		jwtKey, _ := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, clk.Now())
		krSt, _ := keyring.NewMemoryStore(jwtKey)
		kr, _ := keyring.NewManager(krSt)
		aesRaw := make([]byte, 32)
		_, _ = rand.Read(aesRaw)
		enc, _ := keyring.StaticEncryptor("jrn01-enc", aesRaw)
		idSvc, _ := modid.NewService(modid.Config{
			Store: idStore, KeyRing: kr, Encryptor: enc, Issuer: "https://saas.example.com", Audience: "api",
			Uniqueness: modid.UniquenessPerTenant, AccessTTL: 5 * time.Minute, RefreshTTL: time.Hour, SessionTTL: time.Hour,
			PasswordParams: modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1}, Clock: clk,
		})

		actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(orgProv))
		jwtPipe, _ := secid.NewPipeline(idSvc.AccessTokenVerifier())
		polReg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "projects", DisplayName: "Projects"})
			b.Add(policy.PermissionDefinition{Code: "project.create", Group: "projects"})
			return nil
		}))
		gStore := policy.NewMemoryGrantStore()
		authz := &policy.GrantAuthorizer{Store: gStore, Registry: polReg}
		seqStore := sequence.NewStore(env.Dialect)

		var orgRef scope.ScopeRef
		var memberAcc modid.Account
		var memberToken string

		t.Run("happy-full-saas-onboarding-through-http-resource-and-audit-chain", func(t *testing.T) {
			// 1. Host provisions tenant "t-alpha".
			actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

			// 2. Register admin account, enroll & confirm TOTP, login with TOTP.
			adminAcc, err := idSvc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "admin@alpha.io", Username: "admin", Password: "CorrectHorseBattery!1",
			})
			if err != nil {
				t.Fatalf("Register admin: %v", err)
			}
			enr, _ := idSvc.EnrollTOTP(context.Background(), "t-alpha", adminAcc.ID, "SaaS")
			code, _, _ := modid.GenerateTOTPCode(enr.Secret, clk.Now())
			_, _ = idSvc.ConfirmTOTP(context.Background(), "t-alpha", adminAcc.ID, code)
			clk.Advance(30 * time.Second)
			code2, _, _ := modid.GenerateTOTPCode(enr.Secret, clk.Now())
			adminToks, err := idSvc.Login(context.Background(), modid.LoginRequest{
				TenantID: "t-alpha", Identifier: "admin@alpha.io", Password: "CorrectHorseBattery!1", TOTPCode: code2,
			})
			if err != nil || adminToks.AccessToken == "" {
				t.Fatalf("TOTP login admin: %v", err)
			}
			actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: adminAcc.ID, Kind: "user"}, 1)
			adminCtx := actors.AsUser(t, "t-alpha", adminAcc.ID)

			// 3. Admin creates Enterprise & Organization.
			ent, err := orgStore.CreateEnterprise(adminCtx, contracts.CreateEnterprise{
				TenantID: "t-alpha", Slug: "acme-ent", IdempotencyKey: "jrn1-ent",
			})
			if err != nil {
				t.Fatalf("CreateEnterprise: %v", err)
			}
			org, err := orgStore.CreateOrganization(adminCtx, contracts.CreateOrganization{
				TenantID: "t-alpha", EnterpriseID: &ent.Ref.ID, Slug: "eng-org", IdempotencyKey: "jrn1-org",
			})
			if err != nil {
				t.Fatalf("CreateOrganization: %v", err)
			}
			orgRef = org.Ref

			// 4. Register member, grant tenant membership, add to organization as member.
			memberAcc, _ = idSvc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "dev@alpha.io", Username: "dev", Password: "CorrectHorseBattery!2",
			})
			actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: memberAcc.ID, Kind: "user"}, 1)
			if _, err := orgStore.SetOrganizationMembership(adminCtx, contracts.SetMembership{
				Command:   contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "jrn1-mem"},
				Principal: scope.PrincipalRef{ID: memberAcc.ID, Kind: "user"},
				Role:      "member",
			}); err != nil {
				t.Fatalf("SetOrganizationMembership: %v", err)
			}
			memberToks, _ := idSvc.Login(context.Background(), modid.LoginRequest{
				TenantID: "t-alpha", Identifier: "dev@alpha.io", Password: "CorrectHorseBattery!2",
			})
			memberToken = memberToks.AccessToken
			_ = gStore.SetGrant(context.Background(), policy.Grant{
				Scope: org.Ref, Provider: policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: memberAcc.ID, Kind: "user"}),
				Permission:  "project.create", Decision: policy.Allow,
			})

			// 5. Member executes HTTP CommandEndpoint inside org scope, creating project sequence + hash-chained audit record!
			endpoints, err := htransport.NewEndpoints(htransport.EndpointConfig{
				Timeout: 3 * time.Second, MaxBodyBytes: 64 * 1024, Manager: mgr,
				AuthenticateCredential: jwtPipe.AuthenticateCredential,
				ResolveTenant: func(ctx context.Context, r *http.Request) (context.Context, error) {
					return actors.Resolver.Resolve(ctx, r.Header.Get("X-Tenant-ID"), "")
				},
				ResolveScope: func(ctx context.Context, r *http.Request) (context.Context, error) {
					return actors.Registry.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: r.Header.Get("X-Org-ID")})
				},
				Authorize: func(ctx context.Context, perm string) error {
					return policy.Require(ctx, authz, perm, nil)
				},
			})
			if err != nil {
				t.Fatalf("NewEndpoints: %v", err)
			}
			h, err := htransport.CommandEndpoint(endpoints, func(ctx context.Context, in htransport.Input[map[string]string]) (map[string]any, error) {
				n, err := seqStore.Next(ctx, "projects", "2026")
				if err != nil {
					return nil, err
				}
				if _, err := audMgr.Record(ctx, audit.Record{
					Action: "project.create", Resource: "project:" + in.Body["name"], Result: "ok", Trace: "jrn01-http",
				}); err != nil {
					return nil, err
				}
				return map[string]any{"seq": n, "org": org.Ref.ID}, nil
			}, htransport.WithPermission("project.create"), htransport.WithStatus(http.StatusCreated))
			if err != nil {
				t.Fatalf("CommandEndpoint: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/projects", strings.NewReader(`{"name":"apollo"}`))
			req.Header.Set("Authorization", "Bearer "+memberToken)
			req.Header.Set("X-Tenant-ID", "t-alpha")
			req.Header.Set("X-Org-ID", org.Ref.ID)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				t.Fatalf("member project create status=%d (%s)", rec.Code, rec.Body.String())
			}

			// 6. Verify audit hash chain + Observer DB inventory!
			rep, err := audChain.VerifyChain(adminCtx, "t-alpha")
			if err != nil || !rep.Valid || rep.VerifiedCount < 1 {
				t.Fatalf("VerifyChain = (%+v, %v)", rep, err)
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_identity", "accounts"), "tenant_id='t-alpha'") != 2 {
				t.Fatal("Observer expected 2 identity accounts in t-alpha")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_organization", "organizations"), "tenant_id='t-alpha'") != 1 {
				t.Fatal("Observer expected 1 organization")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_audit", "chain_links"), "tenant_id='t-alpha'") < 1 {
				t.Fatal("Observer expected hash-chain links")
			}
		})

		t.Run("negative-outsider-cannot-bind-org-scope", func(t *testing.T) {
			outsider := actors.AsUser(t, "t-alpha", "outsider")
			_ = outsider
			if _, err := actors.TryAsPrincipal(context.Background(), "t-alpha", scope.PrincipalRef{ID: "outsider", Kind: "user"}, orgRef); err == nil {
				t.Fatal("expected non-member outsider to be rejected from org scope")
			}
		})

		t.Run("boundary-beta-tenant-isolated-from-alpha-audit-chain", func(t *testing.T) {
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			rep, err := audChain.VerifyChain(betaCtx, "t-beta")
			if err != nil || !rep.Valid || rep.VerifiedCount != 0 {
				t.Fatalf("beta VerifyChain = (%+v, %v), want empty valid", rep, err)
			}
		})
	})
}

var _ = json.RawMessage{}
