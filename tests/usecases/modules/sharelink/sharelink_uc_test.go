package sharelink_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	sharelinkdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	slhttp "github.com/pangolin-framework/pangolin/modules/sharelink/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

// sharelinkUC calls owner operations through the transport Command/Query path
// (a UOW on the application role) and redemption the way the redeem endpoint
// does. On PostgreSQL redemption resolves tokens through the SECURITY DEFINER
// functions get_by_token_hash/consume_use granted to the application role.
type sharelinkUC struct {
	svc *sharelink.Service
	mgr uow.UnitOfWorkManager
}

func (s sharelinkUC) Create(ctx context.Context, req sharelink.CreateRequest) (sharelink.Link, string, error) {
	var (
		link  sharelink.Link
		token string
	)
	err := ucharness.Exec(s.mgr, ctx, func(work context.Context) error {
		var err error
		link, token, err = s.svc.Create(work, req)
		return err
	})
	return link, token, err
}

func (s sharelinkUC) List(ctx context.Context, resourceType, resourceID string) ([]sharelink.Link, error) {
	return ucharness.InQuery(s.mgr, ctx, func(work context.Context) ([]sharelink.Link, error) {
		return s.svc.List(work, resourceType, resourceID)
	})
}

func (s sharelinkUC) Revoke(ctx context.Context, id string) error {
	return ucharness.Exec(s.mgr, ctx, func(work context.Context) error { return s.svc.Revoke(work, id) })
}

func (s sharelinkUC) Redeem(ctx context.Context, token, action string) (sharelink.Grant, error) {
	return s.svc.Redeem(ctx, token, action)
}

func setupSharelink(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, opts ...sharelink.Option) (sharelinkUC, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SharelinkMigration(env.Engine),
	)
	st, err := sharelinkdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("sharelinkdb.NewStore: %v", err)
	}
	allOpts := append([]sharelink.Option{sharelink.WithClock(clk)}, opts...)
	svc, err := sharelink.NewService(st, allOpts...)
	if err != nil {
		t.Fatalf("sharelink.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return sharelinkUC{svc: svc, mgr: env.NewUOW()}, actors
}

func TestUC_SHR_01_CreateReturnsTokenOnceDBStoresHashOnly(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, actors := setupSharelink(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_sharelink", "links")

		var link sharelink.Link
		var rawTok string

		t.Run("happy-create-returns-raw-token-once-and-persists-hash-only", func(t *testing.T) {
			var err error
			link, rawTok, err = svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "d1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
			})
			if err != nil || rawTok == "" || link.ID == "" {
				t.Fatalf("Create = (%+v, %q, %v)", link, rawTok, err)
			}
			var storedHash string
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row("SELECT token_hash FROM "+tbl+" WHERE id="+p1, link.ID).Scan(&storedHash); err != nil {
				t.Fatalf("scan token_hash: %v", err)
			}
			if storedHash != sharelink.HashToken(rawTok) || strings.Contains(storedHash, rawTok) {
				t.Fatalf("stored token_hash mismatch/leak: %q", storedHash)
			}
		})

		t.Run("negative-list-never-exposes-raw-token", func(t *testing.T) {
			links, err := svc.List(alphaCtx, "doc", "d1")
			if err != nil || len(links) != 1 {
				t.Fatalf("List = (%+v, %v)", links, err)
			}
			if links[0].TokenHash == rawTok {
				t.Fatal("List returned plaintext token")
			}
		})

		t.Run("boundary-invalid-create-request-rejected", func(t *testing.T) {
			if _, _, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "", ResourceID: "d1", AllowedActions: []string{"read"}, TTL: time.Hour,
			}); !errors.Is(err, sharelink.ErrInvalid) {
				t.Fatalf("empty resource type err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_SHR_02_AllowedActionPassesDisallowedRejected(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "shr_02")
	clk := ucharness.NewDefaultClock()
	svc, actors := setupSharelink(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	_, rawTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
		ResourceType: "file", ResourceID: "f1", AllowedActions: []string{"download", "preview"}, AllowAnonymous: true, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	t.Run("happy-allowed-action-succeeds-and-returns-grant", func(t *testing.T) {
		g, err := svc.Redeem(context.Background(), rawTok, "download")
		if err != nil || g.ResourceID != "f1" || g.Action != "download" {
			t.Fatalf("Redeem = (%+v, %v)", g, err)
		}
	})

	t.Run("negative-disallowed-action-returns-ErrActionDenied", func(t *testing.T) {
		if _, err := svc.Redeem(context.Background(), rawTok, "delete"); !errors.Is(err, sharelink.ErrActionDenied) {
			t.Fatalf("disallowed action err = %v, want ErrActionDenied", err)
		}
	})

	t.Run("boundary-empty-action-rejected", func(t *testing.T) {
		if _, err := svc.Redeem(context.Background(), rawTok, ""); err == nil {
			t.Fatal("expected empty action to fail")
		}
	})
}

func TestUC_SHR_03_MaxUses5Concurrent20RedemptionsExactly5Succeed(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, actors := setupSharelink(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_sharelink", "links")

		link, rawTok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
			ResourceType: "doc", ResourceID: "cap-1", AllowedActions: []string{"read"}, AllowAnonymous: true, MaxUses: 5, TTL: time.Hour,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		t.Run("happy-20-concurrent-redemptions-exact-5-succeed-15-exhausted", func(t *testing.T) {
			var okCount, exhaustedCount atomic.Int64
			errs := ucharness.RunBarrier(20, func(int) error {
				_, err := svc.Redeem(context.Background(), rawTok, "read")
				if err == nil {
					okCount.Add(1)
					return nil
				}
				if errors.Is(err, sharelink.ErrUsageExhausted) {
					exhaustedCount.Add(1)
					return nil
				}
				return err
			})
			if len(errs) > 0 || okCount.Load() != 5 || exhaustedCount.Load() != 15 {
				t.Fatalf("ok=%d exhausted=%d errs=%v, want 5/15/empty", okCount.Load(), exhaustedCount.Load(), errs)
			}
			var used int64
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row("SELECT used_count FROM "+tbl+" WHERE id="+p1, link.ID).Scan(&used); err != nil {
				t.Fatalf("scan used_count: %v", err)
			}
			if used != 5 {
				t.Fatalf("DB used_count = %d, want 5", used)
			}
		})

		t.Run("negative-21st-redeem-still-returns-ErrUsageExhausted", func(t *testing.T) {
			if _, err := svc.Redeem(context.Background(), rawTok, "read"); !errors.Is(err, sharelink.ErrUsageExhausted) {
				t.Fatalf("post-cap err = %v, want ErrUsageExhausted", err)
			}
		})

		t.Run("boundary-negative-max-uses-rejected-at-create", func(t *testing.T) {
			if _, _, err := svc.Create(alphaCtx, sharelink.CreateRequest{
				ResourceType: "doc", ResourceID: "d", AllowedActions: []string{"read"}, MaxUses: -1, TTL: time.Hour,
			}); !errors.Is(err, sharelink.ErrInvalid) {
				t.Fatalf("negative MaxUses err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_SHR_04_TTLExpirationAndInstantRevoke(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "shr_04")
	clk := ucharness.NewDefaultClock()
	svc, actors := setupSharelink(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-expired-link-returns-ErrExpired", func(t *testing.T) {
		_, tok, _ := svc.Create(alphaCtx, sharelink.CreateRequest{
			ResourceType: "doc", ResourceID: "exp-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Minute,
		})
		clk.Advance(2 * time.Minute)
		if _, err := svc.Redeem(context.Background(), tok, "read"); !errors.Is(err, sharelink.ErrExpired) {
			t.Fatalf("expired err = %v, want ErrExpired", err)
		}
	})

	t.Run("negative-revoked-link-immediately-returns-ErrRevoked", func(t *testing.T) {
		link, tok, _ := svc.Create(alphaCtx, sharelink.CreateRequest{
			ResourceType: "doc", ResourceID: "rev-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
		})
		if err := svc.Revoke(alphaCtx, link.ID); err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		if _, err := svc.Redeem(context.Background(), tok, "read"); !errors.Is(err, sharelink.ErrRevoked) {
			t.Fatalf("revoked err = %v, want ErrRevoked", err)
		}
	})

	t.Run("happy-active-link-within-ttl-succeeds", func(t *testing.T) {
		_, tok, _ := svc.Create(alphaCtx, sharelink.CreateRequest{
			ResourceType: "doc", ResourceID: "ok-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
		})
		if _, err := svc.Redeem(context.Background(), tok, "read"); err != nil {
			t.Fatalf("Redeem valid link: %v", err)
		}
	})
}

func TestUC_SHR_05_AllowAnonymousFalseRequiresAuthenticatedUser(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "shr_05")
	clk := ucharness.NewDefaultClock()
	svc, actors := setupSharelink(t, env, clk, sharelink.WithIdentityReader(secid.Identity))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	_, tok, err := svc.Create(alphaCtx, sharelink.CreateRequest{
		ResourceType: "doc", ResourceID: "auth-only-1", AllowedActions: []string{"read"}, AllowAnonymous: false, TTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	t.Run("negative-anonymous-redemption-returns-ErrAuthRequired", func(t *testing.T) {
		if _, err := svc.Redeem(context.Background(), tok, "read"); !errors.Is(err, sharelink.ErrAuthRequired) {
			t.Fatalf("anon redeem err = %v, want ErrAuthRequired", err)
		}
	})

	t.Run("happy-authenticated-user-redeems-successfully", func(t *testing.T) {
		viewerCtx := actors.AsUser(t, "t-beta", "bob")
		g, err := svc.Redeem(viewerCtx, tok, "read")
		if err != nil || g.ResourceID != "auth-only-1" {
			t.Fatalf("authenticated redeem = (%+v, %v)", g, err)
		}
	})

	t.Run("boundary-unknown-token-returns-ErrNotFound", func(t *testing.T) {
		if _, err := svc.Redeem(alphaCtx, "bogus-token", "read"); !errors.Is(err, sharelink.ErrNotFound) {
			t.Fatalf("unknown token err = %v, want ErrNotFound", err)
		}
	})
}

func TestUC_SHR_07_OwnerScopeIsolationAndHTTPPermissions(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "shr_07")
	clk := ucharness.NewDefaultClock()
	svc, actors := setupSharelink(t, env, clk)

	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(sharelink.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}

	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "bob")
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: sharelink.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: sharelink.PermissionRead, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: sharelink.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: sharelink.PermissionRead, Decision: policy.Allow})

	h, err := slhttp.NewHandler(svc.svc, authz)
	if err != nil {
		t.Fatalf("slhttp.NewHandler: %v", err)
	}

	call := func(ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	linkAlpha, _, _ := svc.Create(alphaCtx, sharelink.CreateRequest{
		ResourceType: "doc", ResourceID: "alpha-doc", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
	})

	t.Run("happy-alpha-creates-and-lists-own-links-isolated-from-beta", func(t *testing.T) {
		recA := call(alphaCtx, http.MethodGet, "/share-links?resource_type=doc&resource_id=alpha-doc", "")
		if recA.Code != http.StatusOK || !strings.Contains(recA.Body.String(), linkAlpha.ID) {
			t.Fatalf("alpha list=%d (%s)", recA.Code, recA.Body.String())
		}
		recB := call(betaCtx, http.MethodGet, "/share-links?resource_type=doc&resource_id=alpha-doc", "")
		if recB.Code != http.StatusOK || strings.Contains(recB.Body.String(), linkAlpha.ID) {
			t.Fatalf("beta leaked alpha link: %d (%s)", recB.Code, recB.Body.String())
		}
	})

	t.Run("negative-beta-cannot-revoke-alpha-link-and-no-perm-returns-403", func(t *testing.T) {
		if rec := call(betaCtx, http.MethodDelete, "/share-links/"+linkAlpha.ID, ""); rec.Code == http.StatusOK || rec.Code == http.StatusNoContent {
			t.Fatalf("beta unexpectedly revoked alpha link: %d", rec.Code)
		}
		noPerm := actors.AsUser(t, "t-alpha", "charlie")
		if rec := call(noPerm, http.MethodPost, "/share-links", `{"resource_type":"doc","resource_id":"d","allowed_actions":["read"],"ttl_seconds":60}`); rec.Code != http.StatusForbidden {
			t.Fatalf("unauthorized POST=%d, want 403", rec.Code)
		}
	})

	t.Run("boundary-invalid-json-returns-400", func(t *testing.T) {
		if rec := call(alphaCtx, http.MethodPost, "/share-links", "{bad"); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad JSON=%d, want 400", rec.Code)
		}
	})
}
