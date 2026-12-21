package oidcserver_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	store "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/upstreamoidc"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	krdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	"golang.org/x/oauth2"
)

func boundUser(ctx context.Context, tenant, id string) context.Context {
	return must(scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: id}, tenant, true
	}).Bind(ctx, scope.ScopeRef{Kind: "tenant", TenantID: tenant, ID: tenant}))
}

func createRP(t *testing.T, s *op.Server, issuer, tenant, id, callback string, options ...func(*op.Client)) string {
	t.Helper()
	origin := strings.Split(issuer, "/t/")[0]
	h := must(s.Admin(origin, func(r *http.Request) (context.Context, error) { return boundUser(r.Context(), tenant, "admin"), nil }))
	client := op.Client{ID: id, Name: "Local RP", Kind: "confidential", Scopes: []string{"openid", "api.read"}, RedirectURIs: []string{callback}, LogoutURIs: []string{strings.TrimSuffix(callback, "/callback") + "/post_logout_redirect"}}
	for _, configure := range options {
		configure(&client)
	}
	r := httptest.NewRequest("POST", issuer+"/api/v1/oidc-admin/clients", strings.NewReader(string(must(json.Marshal(client)))))
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != 201 {
		t.Fatal("register RP", out.Code)
	}
	var data struct {
		Secret string `json:"clientSecret"`
	}
	ok(json.Unmarshal(out.Body.Bytes(), &data))
	return data.Secret
}

func exchange(t *testing.T, s http.Handler, issuer, secret, body string, want int) map[string]any {
	t.Helper()
	r := httptest.NewRequest("POST", issuer+"/token", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth("demo", secret)
	out := httptest.NewRecorder()
	s.ServeHTTP(out, r)
	var result map[string]any
	ok(json.Unmarshal(out.Body.Bytes(), &result))
	if out.Code != want || want != 200 && (result["access_token"] != nil || result["refresh_token"] != nil) {
		t.Fatalf("exchange got %d want %d error=%v", out.Code, want, result["error"])
	}
	return result
}

func TestOwnerAcrossNodes(t *testing.T) {
	engines := []string{"sqlite"}
	if os.Getenv("OIDC_TEST_THREE") == "1" {
		engines = append(engines, "postgres", "mysql")
	}
	for _, engine := range engines {
		t.Run(engine, func(t *testing.T) {
			ctx := t.Context()
			tenant := "gate" + strings.ToLower(oauth2.GenerateVerifier()[:10])
			issuer := "https://op.example.org/t/" + tenant
			file := t.TempDir() + "/op.db"
			bootstrap := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM})))
			a := openNode(t, engine, file, bootstrap)
			d := a.d
			sources := map[string]fs.FS{"tenant": tenancydb.MigrationsFor(d.Engine), "scope": migration.ScopeMigrationsFor(d.Engine), "org": organization.MigrationsFor(d.Engine), "idem": idempotency.MigrationsFor(d.Engine), "keys": krdb.MigrationsFor(d.Engine)}
			runner := must(migration.New(a.db, d, migration.JoinFS(sources), 3000001, 5000000))
			ok(runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tenant", Directory: "tenant"}, {Module: "scope", Directory: "scope", DependsOn: []string{"tenant"}}, {Module: "org", Directory: "org", DependsOn: []string{"scope"}}, {Module: "idem", Directory: "idem"}, {Module: "keys", Directory: "keys"}}))
			b := openNode(t, engine, file, bootstrap)
			kek := make([]byte, 32)
			_, err := rand.Read(kek)
			ok(err)
			wrapper := must(keyring.StaticEncryptor("test", kek))
			config := func(n *node) op.Config {
				keys := must(keyring.NewManager(must(krdb.NewStore(n.db, d, wrapper))))
				enc := must(keyring.NewAESGCMEncryptor(keys, true))
				return op.Config{Tenant: tenant, Issuer: issuer, Identity: n.identity, Keys: keys, Store: must(store.New(d, enc)), UOW: n.mgr, Audit: audit.NewRecorder(d), Product: "Gate", Clock: clock.System(), UserAudience: "reports", ServiceAudience: "worker", Scopes: []string{"api.read"}, Authorize: func(context.Context, op.Access) error { return nil }}
			}
			ca, cb := config(a), config(b)
			must(ca.Keys.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
			user := must(a.svc.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
			principal := scope.PrincipalRef{Kind: "user", ID: user.ID}
			for _, id := range []string{"admin", user.ID} {
				q := fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)", d.Table("pangolin_security", "tenant_memberships"), d.Placeholders(1, 5))
				_, e := a.db.ExecContext(ctx, q, tenant, "user", id, "active", 1)
				ok(e)
			}
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,state,version) VALUES(%s)", d.Table("pangolin", "resource_scopes"), d.Placeholders(1, 5))
			_, err = a.db.ExecContext(ctx, q, tenant, "tenant", tenant, "active", 1)
			ok(err)
			admin := boundUser(ctx, tenant, "admin")
			org := func(n *node) *organization.Store {
				copyBytes := func(b []byte) ([]byte, error) { return b, nil }
				idem := must(idempotency.New(idempotency.Config{MaxKeyBytes: 128, MaxBodyBytes: 64 << 10, RetryWindow: time.Second, Retention: time.Hour, Protect: copyBytes, Unprotect: copyBytes, Dialect: d}, func(context.Context, string) error { return nil }))
				return must(organization.NewStore(organization.StoreOptions{AuthorityDB: n.db, Dialect: d, Manager: n.mgr, Tenants: tenancydb.Authority{DB: n.db, Dialect: d}, Identity: func(ctx context.Context) (scope.PrincipalRef, string, bool) {
					b, yes := scope.Current(ctx)
					return b.Principal, b.Ref.TenantID, yes
				}, Permissions: organization.PermissionFunc(func(context.Context, organization.Snapshot, string) error { return nil }), Effects: organization.EffectsFunc(func(ctx context.Context, ch organization.Change) error {
					return audit.NewRecorder(d).Record(ctx, audit.Record{Action: ch.Action, Resource: ch.Target.ID, Result: "succeeded", Trace: "gate"})
				}), UseChecker: organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) { return false, nil }), Idempotency: idem}))
			}
			left, right := org(a), org(b)
			ref := must(left.CreateOrganization(admin, contracts.CreateOrganization{TenantID: tenant, Slug: "gate", IdempotencyKey: "create"})).Ref
			cmd := func(ver int64, key string) contracts.Command {
				return contracts.Command{Target: ref, ExpectedVersion: ver, IdempotencyKey: key}
			}
			must(left.SetOrganizationMembership(admin, contracts.SetMembership{Command: cmd(1, "join"), Principal: principal, Role: "member"}))
			grants := policy.NewMemoryGrantStore()
			ok(grants.SetGrant(ctx, policy.Grant{Scope: ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(principal), Permission: "reports.read", Decision: policy.Allow}))
			membershipFor := func(n *node, org *organization.Store) store.CatalogMembership {
				return store.CatalogMembership{Membership: must(organization.NewProvider(org)), Tenants: tenancydb.Authority{DB: n.db, Dialect: d}, Dialect: d}
			}
			var revision string
			for c, membership := range map[*op.Config]store.CatalogMembership{&ca: membershipFor(a, left), &cb: membershipFor(b, right)} {
				c.Owners = map[string]op.OwnerPolicy{"demo": {Ref: ref, Membership: membership, Permissions: &policy.GrantAuthorizer{Store: grants}, Permission: "reports.read"}}
				ok(c.UOW.Within(admin, uow.Options{Mode: uow.ReadOnly}, func(ctx context.Context) error {
					current, err := membership.CheckMembership(ctx, principal, ref)
					if err != nil {
						return err
					}
					if current == "" || revision != "" && revision != current {
						return errors.New("membership revision differs across OP nodes")
					}
					revision = current
					return nil
				}))
			}
			t.Run("catalog", func(t *testing.T) {
				m := membershipFor(a, left)
				if _, err := m.CheckMembership(ctx, principal, ref); err == nil {
					t.Fatal("missing scope accepted")
				}
				ok(a.mgr.Within(admin, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
					other := ref
					other.TenantID = "other"
					if _, e := m.CheckMembership(work, principal, other); e == nil {
						return errors.New("another tenant accepted")
					}
					if _, e := m.CheckMembership(work, scope.PrincipalRef{ID: "missing", Kind: "user"}, ref); e == nil {
						return errors.New("missing tenant membership accepted")
					}
					if _, e := m.CheckMembership(work, principal, scope.ScopeRef{}); e == nil {
						return errors.New("invalid owner accepted")
					}
					other = ref
					other.ID = "00000000-0000-4000-8000-000000000000"
					if _, e := m.CheckMembership(work, principal, other); e == nil {
						return errors.New("absent owner accepted")
					}
					fake := &membership{ref: ref, user: principal}
					fake.revision.Store(-2)
					m.Membership = fake
					if _, e := m.CheckMembership(work, principal, ref); !errors.Is(e, scope.ErrAuthorityUnavailable) {
						return errors.New("empty revision accepted")
					}
					return nil
				}))
			})
			first, second := must(op.New(ctx, ca)), must(op.New(ctx, cb))
			secret := createRP(t, first, issuer, tenant, "demo", "https://rp.test/cb")
			t.Run("shared-state", func(t *testing.T) { sharedState(t, ca, cb, second) })
			code := authorizeInPeer(t, first, issuer)
			// Start a live grant sweep and redemption at the same barrier.
			sweep := make(chan error, 1)
			start := make(chan struct{})
			go func() {
				<-start
				_, err := first.Cleanup(ctx, op.Cursor{Kind: "grant"}, 10)
				sweep <- err
			}()
			close(start)
			pair := exchange(t, second, issuer, secret, code, 200)
			ok(<-sweep)
			refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {pair["refresh_token"].(string)}}.Encode()
			peerConsent(t, second, issuer, func(_ map[string]*http.Cookie) {
				ok(left.RemoveOrganizationMembership(admin, contracts.RemoveMembership{Command: cmd(2, "leave"), Principal: principal}))
				exchange(t, second, issuer, secret, refresh, 400)
				must(left.SetOrganizationMembership(admin, contracts.SetMembership{Command: cmd(3, "rejoin"), Principal: principal, Role: "member"}))
			})
			exchange(t, first, issuer, secret, refresh, 400)
			peerConsent(t, first, issuer, func(jar map[string]*http.Cookie) {
				sess, _, err := a.svc.VerifySession(ctx, jar["__Secure-op-sid"].Value)
				ok(err)
				ok(b.svc.RevokeSession(ctx, tenant, user.ID, sess.ID))
			})
			peerConsent(t, first, issuer, func(jar map[string]*http.Cookie) {
				other := must(b.svc.Login(ctx, identity.LoginRequest{TenantID: tenant, Identifier: "demo", Password: "Test-only-3xy!"}))
				jar["__Secure-op-sid"].Value = other.SessionToken
			})
			peerConsent(t, second, issuer, func(jar map[string]*http.Cookie) {
				other := tenant + "-other"
				must(a.svc.Register(ctx, identity.RegisterRequest{TenantID: other, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
				login := must(a.svc.Login(ctx, identity.LoginRequest{TenantID: other, Identifier: "demo", Password: "Test-only-3xy!"}))
				jar["__Secure-op-sid"].Value = login.SessionToken
			})
			exchange(t, first, issuer, secret, authorizeInPeer(t, second, issuer), 200)
			t.Run("compatibility", func(t *testing.T) {
				ca.Owners["remember"], cb.Owners["remember"] = ca.Owners["demo"], cb.Owners["demo"]
				checkCompatibility(t, ca, cb, func() {
					ok(left.RemoveOrganizationMembership(admin, contracts.RemoveMembership{Command: cmd(4, "leave-again"), Principal: principal}))
					must(left.SetOrganizationMembership(admin, contracts.SetMembership{Command: cmd(5, "rejoin-again"), Principal: principal, Role: "member"}))
				})
			})
			t.Run("effects", func(t *testing.T) { checkEffects(t, a, ca, cb, admin) })
		})
	}
}

func checkEffects(t *testing.T, n *node, a, b op.Config, admin context.Context) {
	queue := must(ev.NewStore(n.db, n.d, outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: 500 * time.Millisecond, MaxAttempts: 3}))
	for _, kind := range []string{"required", "force-root", "append", "commit", "disconnected"} {
		t.Run(kind, func(t *testing.T) {
			injected := errors.New("injected effect failure")
			var appended, inside bool
			msg := distributed.Envelope{ID: a.Tenant + "-" + kind, Type: "oidc.client.changed", SchemaVersion: 1, OccurredAt: a.Clock.Now().UTC(), TenantID: a.Tenant, ScopeKind: "tenant", ScopeID: a.Tenant, CorrelationID: "gate", CausationID: "rotate", Producer: "oidcserver", Payload: json.RawMessage(`{}`)}
			raw := must(distributed.Encode(msg))
			c := a
			c.Append = func(ctx context.Context, _ audit.Record) error {
				if err := queue.Append(ctx, msg, raw); err != nil {
					return err
				}
				appended = true
				switch kind {
				case "append":
					return injected
				case "commit", "disconnected":
					return nil
				}
				opts := uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}
				if kind == "force-root" {
					opts.Propagation = uow.Nested
				}
				// Even a swallowed error cannot restore the root's ability to commit.
				_ = c.UOW.Within(ctx, opts, func(child context.Context) error {
					inside = true
					if kind == "force-root" {
						return uow.ForceRootRollback(child, injected)
					}
					return injected
				})
				return nil
			}
			origin := strings.Split(a.Issuer, "/t/")[0]
			h := must(must(op.New(t.Context(), c)).Admin(origin, func(*http.Request) (context.Context, error) { return admin, nil }))
			rev := 1
			if kind == "disconnected" {
				rev = 2
			}
			r := httptest.NewRequest("POST", a.Issuer+"/api/v1/oidc-admin/clients/demo/rotate-secret", strings.NewReader(fmt.Sprintf(`{"revision":%d}`, rev)))
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			if kind == "disconnected" {
				lost := &lostResponse{ResponseRecorder: w}
				h.ServeHTTP(lost, r)
				if !lost.attempted || w.Code != 200 || w.Body.Len() != 0 {
					t.Fatal("missing post-commit write failure")
				}
				retry := httptest.NewRecorder()
				r.Body = io.NopCloser(strings.NewReader(`{"revision":2}`))
				h.ServeHTTP(retry, r)
				if retry.Code != 409 || strings.Contains(retry.Body.String(), "clientSecret") {
					t.Fatal("secret reissued")
				}
			} else {
				h.ServeHTTP(w, r)
			}
			success := kind == "commit"
			if !appended || (kind == "required" || kind == "force-root") && !inside || (w.Code >= 200 && w.Code < 300) != (success || kind == "disconnected") || strings.Contains(w.Body.String(), "clientSecret") != success {
				t.Fatalf("response %d appended=%t inner=%t", w.Code, appended, inside)
			}
			var count int
			err := n.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+n.d.Table("pangolin_events", "outbox")+" WHERE event_id="+n.d.Placeholder(1), msg.ID).Scan(&count)
			ok(err)
			want := 0
			if success || kind == "disconnected" {
				want = 1
			}
			if count != want {
				t.Fatalf("outbox rows %d", count)
			}
			ok(b.UOW.Within(admin, uow.Options{Mode: uow.ReadOnly}, func(ctx context.Context) error {
				_, rev, e := b.Store.Read(ctx, "client", "demo")
				if e != nil {
					return e
				}
				expected := int64(1 + want)
				if kind == "disconnected" {
					expected++
				}
				if rev != expected {
					return fmt.Errorf("client revision %d", rev)
				}
				return nil
			}))
		})
	}
}

type lostResponse struct {
	*httptest.ResponseRecorder
	attempted bool
}

func (w *lostResponse) Write([]byte) (int, error) { w.attempted = true; return 0, io.ErrClosedPipe }

func sharedState(t *testing.T, a, b op.Config, second *op.Server) {
	ctx := must(scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "oidcserver"}, a.Tenant, true
	}).Bind(t.Context(), scope.ScopeRef{TenantID: a.Tenant, Kind: "tenant", ID: a.Tenant}))
	makeStore := func(c op.Config) upstream.StateStore {
		return must(upstreamoidc.NewStateStore(c.Tenant, c.UOW, c.Store))
	}
	left, right := makeStore(a), makeStore(b)
	if _, err := upstreamoidc.NewStateStore(a.Tenant, nil, a.Store); err == nil {
		t.Fatal("missing manager accepted")
	}
	if _, _, err := left.TakeState(t.Context(), "untrusted"); err == nil {
		t.Fatal("unbound read")
	}
	ok(a.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if _, _, err := left.TakeState(c, "nested"); err == nil {
			return errors.New("state joined ambient transaction")
		}
		return nil
	}))
	state := upstream.AuthState{TenantID: a.Tenant, Nonce: "once", ExpiresAt: a.Clock.Now().Add(time.Minute)}
	if err := left.PutState(ctx, "invalid-time", upstream.AuthState{TenantID: a.Tenant, ExpiresAt: time.Date(10001, 1, 1, 0, 0, 0, 0, time.UTC)}); err == nil {
		t.Fatal("invalid date accepted")
	}
	if left.PutState(ctx, "foreign", upstream.AuthState{TenantID: "other", ExpiresAt: state.ExpiresAt}) == nil {
		t.Fatal("foreign state")
	}
	ok(left.PutState(ctx, "race", state))
	if left.PutState(ctx, "race", state) == nil {
		t.Fatal("state overwritten")
	}
	ready := make(chan struct{})
	done := make(chan int, 2)
	for _, st := range []upstream.StateStore{left, right} {
		go func() {
			<-ready
			v, found, err := st.TakeState(ctx, "race")
			switch {
			case err != nil || found && v.Nonce != "once":
				done <- 10
			case found:
				done <- 1
			default:
				done <- 0
			}
		}()
	}
	close(ready)
	if (<-done)+(<-done) != 1 {
		t.Fatal("non-atomic state consumption")
	}
	ok(left.PutTicket(ctx, "ticket", upstream.LinkTicket{TenantID: a.Tenant, Subject: "linked", ExpiresAt: state.ExpiresAt}))
	if v, found, err := right.PeekTicket(ctx, "ticket"); err != nil || !found || v.Subject != "linked" {
		t.Fatal("peek")
	}
	if v, found, err := left.TakeTicket(ctx, "ticket"); err != nil || !found || v.Subject != "linked" {
		t.Fatal("take")
	}
	if _, found, err := right.TakeTicket(ctx, "ticket"); err != nil || found {
		t.Fatal("replay")
	}
	state.ExpiresAt = a.Clock.Now().Add(-365 * 24 * time.Hour)
	ok(left.PutState(ctx, "expired", state))
	if must(second.Cleanup(ctx, op.Cursor{Kind: "upstream_state"}, 10)).Deleted != 1 {
		t.Fatal("orphan state")
	}
}
