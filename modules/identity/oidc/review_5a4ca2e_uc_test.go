package oidc_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// pausingRoles pauses the next role grant (non-nil desired set) of one origin,
// before and/or after the real write, to pin an interleaving deterministically.
type pausingRoles struct {
	policy.GrantStore
	mu            sync.Mutex
	origin        string
	before, after func()
	revokeOrigin  string
	afterRevoke   func()
}

// pauseRevoke pauses after the next revocation (nil desired set) of origin.
func (p *pausingRoles) pauseRevoke(origin string, after func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revokeOrigin, p.afterRevoke = origin, after
}

func (p *pausingRoles) pauseGrant(origin string, before, after func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.origin, p.before, p.after = origin, before, after
}

func (p *pausingRoles) SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desired []string) error {
	var before, after func()
	p.mu.Lock()
	if desired != nil && origin == p.origin {
		before, after = p.before, p.after
		p.origin, p.before, p.after = "", nil, nil
	}
	if desired == nil && origin == p.revokeOrigin {
		after = p.afterRevoke
		p.revokeOrigin, p.afterRevoke = "", nil
	}
	p.mu.Unlock()
	if before != nil {
		before()
	}
	err := p.GrantStore.SyncOriginRoles(ctx, target, principal, origin, desired)
	if after != nil {
		after()
	}
	return err
}

type reviewStack struct {
	engine  database.Engine
	svc     *oidc.Service
	other   *oidc.Service // a second administrator on its own Store instance
	store   *oidc.DBStore
	roles   *pausingRoles
	idp     *localTestIdP
	account modid.Account
}

var reviewOwner = scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

func newReviewStack(t *testing.T, engine database.Engine, transactional bool) *reviewStack {
	t.Helper()
	resource, db, dialect := oidcResource(t, engine)
	ctx := context.Background()
	runner, err := migration.New(db, dialect, migration.JoinFS(map[string]fs.FS{"identity": identitydb.MigrationsFor(engine), "oidc": oidc.MigrationsFor(engine), "policy": policydb.MigrationsFor(engine)}), 4000000, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}, {Module: "oidc", Directory: "oidc"}, {Module: "policy", Directory: "policy"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := oidc.NewDBStore(db, dialect)
	otherStore, _ := oidc.NewDBStore(db, dialect)
	grants, _ := policydb.NewStore(db, dialect)
	identities, _ := identitydb.NewStore(db, dialect)
	keys, _ := keyring.NewMemoryStore()
	keyManager, err := keyring.NewManager(keys, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgEd25519, keyring.PurposeOIDCSecret: keyring.AlgAES256GCM}))
	if err != nil {
		t.Fatal(err)
	}
	encryptor, _ := keyring.NewAESGCMEncryptor(keyManager, true)
	clk := clock.NewFake(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
	idp := newLocalTestIdP(t, "http://127.0.0.1:9311", "client", "kid-review", clk.Now)
	identityService, err := modid.NewService(modid.Config{Store: identities, KeyRing: keyManager, Issuer: "https://app.example.test", Audience: "api", Clock: clk,
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8}})
	if err != nil {
		t.Fatal(err)
	}
	roles := &pausingRoles{GrantStore: grants}
	cfg := oidc.Config{Store: store, Identity: identityService, Encryptor: encryptor, RoleStore: roles, Clock: clk,
		AllowInsecureLoopbackForTesting: true,
		HTTPClientForProvider: func(context.Context, oidc.ProviderConfig) (*http.Client, error) {
			return &http.Client{Transport: handlerRoundTripper{handler: idp.mux}}, nil
		}}
	if transactional {
		isolation := uow.ReadCommitted
		switch engine {
		case database.EngineSQLite:
			isolation = uow.Serializable
		case database.EngineMySQL:
			isolation = uow.RepeatableRead // snapshot reads must not hide a concurrent unbind
		}
		mgr, err := uow.NewManager(resource, uow.DefaultOptions{DefaultTimeout: 15 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: isolation})
		if err != nil {
			t.Fatal(err)
		}
		cfg.LinkTx = func(ctx context.Context, tenantID string, fn func(context.Context) error) error {
			registry, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "service", ID: "oidc-login"}, tenantID, true
			}, staticTenant{})
			if err != nil {
				return err
			}
			bound, err := registry.Bind(ctx, scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
			if err != nil {
				return err
			}
			return mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, fn)
		}
	}
	svc, err := oidc.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Store = otherStore
	other, err := oidc.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grants.CreateRole(ctx, policy.Role{Scope: reviewOwner, ID: "editor", Name: "Editor"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{TenantID: "t1", ID: "p", Name: "Provider", IssuerURL: idp.issuer, ClientID: idp.clientID, ClientSecret: "secret",
		RedirectURL: "http://127.0.0.1:8080/cb", RegistrationMode: oidc.RegistrationAuto, GroupRoleMap: map[string]string{"eng": "editor"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	account, err := identityService.Register(ctx, modid.RegisterRequest{TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	principal := scope.PrincipalRef{Kind: "user", ID: account.ID}
	for _, subject := range []string{"subject-a", "subject-b"} {
		if err := store.CreateLink(ctx, oidc.ExternalLink{TenantID: "t1", ProviderID: "p", ProviderGeneration: 1, IssuerURL: idp.issuer, ExternalSubject: subject, AccountID: account.ID, SyncedRoles: []string{"editor"}, LinkedAt: clk.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := grants.SyncOriginRoles(ctx, reviewOwner, principal, oidc.LinkRoleOrigin("p", 1, subject), []string{"editor"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := grants.AssignRole(ctx, policy.RoleAssignment{Scope: reviewOwner, Principal: principal, RoleID: "editor"}); err != nil {
		t.Fatal(err)
	}
	return &reviewStack{engine: engine, svc: svc, other: other, store: store, roles: roles, idp: idp, account: account}
}

// beginLogin starts a login whose IdP answers with subject (the test IdP keeps
// the claims for the next token request, so call it right before the callback).
func (s *reviewStack) beginLogin(t *testing.T, svc *oidc.Service, providerID, subject string) oidc.AuthStartResult {
	t.Helper()
	start, err := svc.BeginAuth(context.Background(), "t1", providerID)
	if err != nil {
		t.Fatal(err)
	}
	s.arm(start, subject)
	return start
}

// arm makes the test IdP answer the next token request for start with a valid
// nonce and subject, so only the service's own checks can reject the callback.
func (s *reviewStack) arm(start oidc.AuthStartResult, subject string) {
	u, _ := url.Parse(start.AuthURL)
	s.idp.nextNonce, s.idp.nextSub, s.idp.nextEmail, s.idp.nextGroups = u.Query().Get("nonce"), subject, subject+"@example.com", []string{"eng"}
}

func (s *reviewStack) origins(t *testing.T) map[string]int {
	t.Helper()
	assignments, err := s.roles.ListRoleAssignments(context.Background(), reviewOwner)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, a := range assignments {
		out[a.Origin]++
	}
	return out
}

// assertUnbound checks the lineage invariant after subject-a was unbound: no
// grant of its origin survives and the manual and sibling sources are intact.
func (s *reviewStack) assertUnbound(t *testing.T) {
	t.Helper()
	got := s.origins(t)
	if got[oidc.LinkRoleOrigin("p", 1, "subject-a")] != 0 || got[policy.OriginManual] != 1 || got[oidc.LinkRoleOrigin("p", 1, "subject-b")] != 1 {
		t.Fatalf("role lineage after unbind = %v", got)
	}
	if _, err := s.store.GetLink(context.Background(), "t1", "p", 1, "subject-a"); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("unbound link still present: %v", err)
	}
}

type callbackOutcome struct {
	result oidc.CallbackResult
	err    error
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// UC-OIDC-06 (M-03): a callback that already read its link and an unbind of the
// same link are serialized: the unbound origin never keeps a grant, a callback
// that ran after the unbind never returns tokens, and other sources survive.
func TestUC_OIDC_06_CallbackRoleSyncAndUnbindShareOneFence(t *testing.T) {
	engines := []database.Engine{database.EngineSQLite, database.EnginePostgres, database.EngineMySQL}
	scenarios := []string{
		"negative-unbind-before-callback-grant-compensating",
		"negative-unbind-before-callback-grant-transactional",
		"boundary-unbind-during-callback-grant-compensating",
		"boundary-unbind-during-callback-grant-transactional",
		"boundary-callback-between-unbind-revoke-and-delete-compensating",
		"boundary-callback-between-unbind-revoke-and-delete-transactional",
	}
	for _, engine := range engines {
		t.Run(string(engine), func(t *testing.T) {
			for _, scenario := range scenarios {
				t.Run(scenario, func(t *testing.T) {
					transactional := len(scenario) > len("transactional") && scenario[len(scenario)-len("transactional"):] == "transactional"
					s := newReviewStack(t, engine, transactional)
					originA := oidc.LinkRoleOrigin("p", 1, "subject-a")
					start := s.beginLogin(t, s.svc, "p", "subject-a")
					if strings.Contains(scenario, "between-unbind-revoke-and-delete") {
						callbackDuringUnbind(t, s, start.State, originA, transactional)
						return
					}
					reached, release := make(chan struct{}), make(chan struct{})
					hook := func() { close(reached); <-release }
					before := scenario[:len("negative")] == "negative"
					if before {
						s.roles.pauseGrant(originA, hook, nil)
					} else {
						s.roles.pauseGrant(originA, nil, hook)
					}
					done := make(chan callbackOutcome, 1)
					go func() {
						res, err := s.svc.HandleCallback(context.Background(), "t1", "p", start.State, "code", "127.0.0.1", "ua")
						done <- callbackOutcome{res, err}
					}()
					waitFor(t, reached, "callback pause point")
					unbind := func() error {
						return s.svc.UnbindAccountLinkForGeneration(context.Background(), "t1", s.account.ID, "p", 1, "subject-a")
					}
					// SQLite write transactions take the database lock when they
					// begin, so a transactional callback serializes the unbind even
					// before its grant; PostgreSQL/MySQL serialize on the origin lock.
					serialized := transactional && (!before || engine == database.EngineSQLite)
					var outcome callbackOutcome
					switch {
					case !serialized:
						// The callback holds no lock here (or none exists): the unbind
						// completes first, and the callback must not outlive it.
						if err := unbind(); err != nil {
							t.Fatalf("unbind: %v", err)
						}
						close(release)
						outcome = <-done
						if outcome.err == nil || outcome.result.Tokens != nil {
							t.Fatalf("callback after unbind returned tokens=%v err=%v", outcome.result.Tokens != nil, outcome.err)
						}
					default:
						// The callback holds the lock: the unbind waits for it.
						unbindDone := make(chan error, 1)
						go func() { unbindDone <- unbind() }()
						select {
						case err := <-unbindDone:
							t.Fatalf("unbind overtook a callback holding the lock: %v", err)
						case <-time.After(300 * time.Millisecond):
						}
						close(release)
						outcome = <-done
						if outcome.err != nil || outcome.result.Tokens == nil {
							t.Fatalf("callback serialized before unbind = %v", outcome.err)
						}
						if err := <-unbindDone; err != nil {
							// SQLite reports a stale write snapshot instead of waiting;
							// nothing changed, so reconciliation is a plain retry.
							if engine != database.EngineSQLite {
								t.Fatalf("unbind: %v", err)
							}
							if err := unbind(); err != nil {
								t.Fatalf("unbind retry: %v", err)
							}
						}
					}
					s.assertUnbound(t)
				})
			}
		})
	}
}

// callbackDuringUnbind pauses the unbind after its first revocation, before the
// link is deleted. A non-transactional callback then still finds the link and
// legitimately logs in; the unbind's post-delete revocation must remove the
// grant it made. A transactional callback has to wait for the unbind instead,
// and then fails because the link is gone.
func callbackDuringUnbind(t *testing.T, s *reviewStack, state, originA string, transactional bool) {
	t.Helper()
	revoked, release := make(chan struct{}), make(chan struct{})
	s.roles.pauseRevoke(originA, func() { close(revoked); <-release })
	unbindDone := make(chan error, 1)
	go func() {
		unbindDone <- s.svc.UnbindAccountLinkForGeneration(context.Background(), "t1", s.account.ID, "p", 1, "subject-a")
	}()
	waitFor(t, revoked, "unbind pause point")
	done := make(chan callbackOutcome, 1)
	go func() {
		res, err := s.svc.HandleCallback(context.Background(), "t1", "p", state, "code", "127.0.0.1", "ua")
		done <- callbackOutcome{res, err}
	}()
	var outcome callbackOutcome
	if !transactional {
		outcome = <-done
		if outcome.err != nil || outcome.result.Tokens == nil {
			t.Fatalf("callback before link deletion = %v", outcome.err)
		}
		close(release)
	} else {
		select {
		case outcome = <-done:
			t.Fatalf("callback overtook an unbind holding the lock: %v", outcome.err)
		case <-time.After(300 * time.Millisecond):
		}
		close(release)
		outcome = <-done
		// Serialized after the unbind, the subject is either fenced out with
		// an error or (link read after the commit) offered a fresh ticket.
		if outcome.result.Tokens != nil || (outcome.err == nil && outcome.result.Status != oidc.CallbackUnbound) {
			t.Fatalf("callback after unbind = %+v err=%v", outcome.result, outcome.err)
		}
	}
	if err := <-unbindDone; err != nil {
		t.Fatalf("unbind: %v", err)
	}
	s.assertUnbound(t)
}

// UC-OIDC-05 (M-02, M-06): provider writes are optimistic on a full-config
// revision, and a deleted provider's incarnation can never be reused by
// pending states, link tickets or administrator snapshots.
func TestUC_OIDC_05_ProviderRevisionAndIncarnationFence(t *testing.T) {
	engines := []database.Engine{database.EngineSQLite, database.EnginePostgres, database.EngineMySQL}
	for _, engine := range engines {
		t.Run(string(engine), func(t *testing.T) {
			ctx := context.Background()
			s := newReviewStack(t, engine, false)
			snapshot := func(svc *oidc.Service, id string) oidc.ProviderConfig {
				t.Helper()
				list, err := svc.ListProviders(ctx, "t1")
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range list {
					if p.ID == id {
						return p
					}
				}
				t.Fatalf("provider %s missing", id)
				return oidc.ProviderConfig{}
			}
			t.Run("negative-same-generation-stale-snapshot-conflicts", func(t *testing.T) {
				a, b := snapshot(s.svc, "p"), snapshot(s.other, "p")
				a.Enabled = false
				if _, err := s.svc.UpsertProvider(ctx, a); err != nil {
					t.Fatal(err)
				}
				b.GroupRoleMap = map[string]string{"eng": "editor", "ops": "editor"}
				if _, err := s.other.UpsertProvider(ctx, b); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("stale snapshot overwrote a concurrent decision: %v", err)
				}
				if got := snapshot(s.svc, "p"); got.Enabled || len(got.GroupRoleMap) != 1 || got.Generation != 1 {
					t.Fatalf("stored provider after stale write = %+v", got)
				}
				fresh := snapshot(s.other, "p")
				fresh.GroupRoleMap = map[string]string{"eng": "editor", "ops": "editor"}
				saved, err := s.other.UpsertProvider(ctx, fresh)
				if err != nil {
					t.Fatalf("explicit update after reload: %v", err)
				}
				if got := snapshot(s.svc, "p"); got.Enabled || len(got.GroupRoleMap) != 2 || got.Revision != saved.Revision || got.Revision != a.Revision+2 {
					t.Fatalf("reloaded update = %+v", got)
				}
			})
			t.Run("happy-identical-save-advances-revision", func(t *testing.T) {
				cur := snapshot(s.svc, "p")
				saved, err := s.svc.UpsertProvider(ctx, cur)
				if err != nil {
					t.Fatalf("identical save misjudged as conflict: %v", err)
				}
				if saved.Revision != cur.Revision+1 || saved.Incarnation != cur.Incarnation {
					t.Fatalf("identical save = %+v", saved)
				}
				if _, err := s.svc.UpsertProvider(ctx, cur); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("replayed snapshot accepted: %v", err)
				}
			})
			t.Run("boundary-delete-recreate-rejects-old-state-ticket-and-admin", func(t *testing.T) {
				q := oidc.ProviderConfig{TenantID: "t1", ID: "q", Name: "Q", IssuerURL: s.idp.issuer, ClientID: s.idp.clientID, ClientSecret: "secret",
					RedirectURL: "http://127.0.0.1:8080/cb", RegistrationMode: oidc.RegistrationAuto, Enabled: true}
				old, err := s.svc.UpsertProvider(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				pending := s.beginLogin(t, s.svc, "q", "new-subject")
				ticketStart := s.beginLogin(t, s.svc, "q", "new-subject")
				unbound, err := s.svc.HandleCallback(ctx, "t1", "q", ticketStart.State, "code", "127.0.0.1", "ua")
				if err != nil || unbound.Status != oidc.CallbackUnbound {
					t.Fatalf("unbound callback = %+v %v", unbound, err)
				}
				if err := s.svc.DeleteProvider(ctx, "t1", "q"); err != nil {
					t.Fatal(err)
				}
				recreated, err := s.svc.UpsertProvider(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				// Same ID, issuer, client, generation and even revision: only the
				// incarnation tells the two providers apart.
				if recreated.Generation != old.Generation || recreated.Revision != old.Revision || recreated.Incarnation == old.Incarnation {
					t.Fatalf("recreated=%+v old=%+v", recreated, old)
				}
				s.arm(pending, "new-subject") // valid nonce: only the incarnation differs
				if _, err := s.svc.HandleCallback(ctx, "t1", "q", pending.State, "code", "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
					t.Fatalf("old pending state accepted by recreated provider: %v", err)
				}
				if _, err := s.svc.CompleteUnboundCreate(ctx, "t1", unbound.LinkTicket, "old_ticket_user", "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
					t.Fatalf("old link ticket accepted by recreated provider: %v", err)
				}
				stale := old
				stale.Name = "stale admin"
				if _, err := s.svc.UpsertProvider(ctx, stale); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("stale admin snapshot applied to recreated provider: %v", err)
				}
				if _, err := s.svc.RotateProviderTrust(ctx, stale); !errors.Is(err, oidc.ErrConflict) {
					t.Fatalf("stale admin rotation applied to recreated provider: %v", err)
				}
				fresh := s.beginLogin(t, s.svc, "q", "new-subject")
				cb, err := s.svc.HandleCallback(ctx, "t1", "q", fresh.State, "code", "127.0.0.1", "ua")
				if err != nil || cb.Status != oidc.CallbackUnbound {
					t.Fatalf("new incarnation login = %+v %v", cb, err)
				}
				created, err := s.svc.CompleteUnboundCreate(ctx, "t1", cb.LinkTicket, "new_incarnation_user", "127.0.0.1", "ua")
				if err != nil || created.Status != oidc.CreateAuthenticated {
					t.Fatalf("new incarnation create = %+v %v", created, err)
				}
			})
		})
	}
}
