package journeys_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	deviceauthdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_JRN_07_CLIDeviceClientAuthAPIKeyRateLimitAndRevocation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "jrn_07")
	clk := ucharness.NewDefaultClock()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.DeviceAuthMigration(env.Engine),
		ucharness.APIKeyMigration(env.Engine),
	)

	devStore, _ := deviceauthdb.NewStore(env.AppDB, env.Dialect)
	devSvc, err := deviceauth.NewService(deviceauth.Config{
		Store: devStore, ApprovalBaseURL: "https://app.example.com/device",
		RegistrationTTL: 5 * time.Minute, ChallengeTTL: time.Minute, ReplayWindow: 30 * time.Second,
		MaxBodyBytes: 64 * 1024, MaxConfirmAttempts: 3, Clock: clk,
	})
	if err != nil {
		t.Fatalf("deviceauth.NewService: %v", err)
	}
	akStore, _ := apikeydb.NewStore(env.AppDB, env.Dialect)
	akSvc, err := apikey.NewService(apikey.Config{Store: akStore, DefaultMode: apikey.AuthorityModeIndependentService, Clock: clk})
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}

	reg, _ := policy.NewRegistry(
		policy.DefinitionProviderFunc(deviceauth.RegisterPermissions),
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "ci", DisplayName: "CI"})
			b.Add(policy.PermissionDefinition{Code: "ci.deploy", Group: "ci"})
			return nil
		}),
	)
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	actors := ucharness.NewActors(t, env)
	aliceCtx := actors.AsUser(t, "t-alpha", "alice")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
	for _, perm := range []string{deviceauth.PermissionManage, apikey.PermissionManage, "ci.deploy"} {
		_ = gStore.SetGrant(context.Background(), policy.Grant{
			Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: perm, Decision: policy.Allow,
		})
	}

	// Rate limiter: max 2 requests per minute per tenant!
	rlStore := ratelimit.NewMemoryStore()
	limiter, err := ratelimit.NewEngine(rlStore, []ratelimit.Rule{
		{Name: "per-tenant", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 2, Window: time.Minute},
	}, ratelimit.WithClock(clk))
	if err != nil {
		t.Fatalf("ratelimit.NewEngine: %v", err)
	}
	rlMW := ratelimit.Middleware(limiter)
	protectedH := rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw := r.Header.Get("X-API-Key"); raw != "" {
			res, err := akSvc.Verify(r.Context(), secid.Credential{Kind: akSvc.Kind(), Value: raw})
			if err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = res
			w.WriteHeader(http.StatusOK)
			return
		}
		if _, err := devSvc.VerifyHTTPRequest(r.Context(), r); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var dev deviceauth.Device
	var issued apikey.IssuedKey

	t.Run("happy-device-login-signed-http-api-key-and-rate-limit-429", func(t *testing.T) {
		// 1. Device registration + approval + challenge verification.
		rStart, err := devSvc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
			TenantID: "t-alpha", DeviceName: "ci-runner", PublicKey: pub, RequireConfirmCode: true,
		})
		if err != nil {
			t.Fatalf("StartRegistration: %v", err)
		}
		dev, err = devSvc.ApproveRegistration(aliceCtx, authz, rStart.ID, rStart.ConfirmCode)
		if err != nil {
			t.Fatalf("ApproveRegistration: %v", err)
		}
		ch, _ := devSvc.IssueChallenge(context.Background(), dev.ID)
		if _, res, err := devSvc.VerifyChallenge(context.Background(), ch.ID, deviceauth.SignChallenge(ch, priv)); err != nil || res.Principal.ID != "alice" {
			t.Fatalf("VerifyChallenge: (%+v, %v)", res, err)
		}

		// 2. Signed HTTP request passes rate limit #1.
		req1 := httptest.NewRequest(http.MethodPost, "/deploy", nil).WithContext(aliceCtx)
		_ = deviceauth.SignHTTPRequest(req1, dev.ID, priv, clk.Now())
		rec1 := httptest.NewRecorder()
		protectedH.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("signed HTTP #1=%d, want 200", rec1.Code)
		}

		// 3. Create CI API key & pass rate limit #2.
		issued, err = akSvc.Create(aliceCtx, authz, apikey.CreateRequest{Name: "ci-key", Permissions: []string{"ci.deploy"}})
		if err != nil {
			t.Fatalf("apikey.Create: %v", err)
		}
		req2 := httptest.NewRequest(http.MethodPost, "/deploy", nil).WithContext(aliceCtx)
		req2.Header.Set("X-API-Key", issued.Secret)
		rec2 := httptest.NewRecorder()
		protectedH.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("API key #2=%d, want 200", rec2.Code)
		}

		// 4. 3rd request hits rate limit -> 429 + Retry-After!
		req3 := httptest.NewRequest(http.MethodPost, "/deploy", nil).WithContext(aliceCtx)
		req3.Header.Set("X-API-Key", issued.Secret)
		rec3 := httptest.NewRecorder()
		protectedH.ServeHTTP(rec3, req3)
		if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") == "" {
			t.Fatalf("3rd req=%d Retry-After=%q, want 429", rec3.Code, rec3.Header().Get("Retry-After"))
		}
	})

	t.Run("negative-revoking-device-and-api-key-rejects-all-subsequent-requests", func(t *testing.T) {
		clk.Advance(2 * time.Minute) // clear rate limit window
		if err := devSvc.Revoke(aliceCtx, authz, dev.ID); err != nil {
			t.Fatalf("device Revoke: %v", err)
		}
		if err := akSvc.Revoke(aliceCtx, authz, issued.Key.ID); err != nil {
			t.Fatalf("apikey Revoke: %v", err)
		}

		reqDev := httptest.NewRequest(http.MethodPost, "/deploy", nil).WithContext(aliceCtx)
		_ = deviceauth.SignHTTPRequest(reqDev, dev.ID, priv, clk.Now())
		recDev := httptest.NewRecorder()
		protectedH.ServeHTTP(recDev, reqDev)
		if recDev.Code != http.StatusUnauthorized {
			t.Fatalf("revoked device HTTP=%d, want 401", recDev.Code)
		}

		reqAK := httptest.NewRequest(http.MethodPost, "/deploy", nil).WithContext(aliceCtx)
		reqAK.Header.Set("X-API-Key", issued.Secret)
		recAK := httptest.NewRecorder()
		protectedH.ServeHTTP(recAK, reqAK)
		if recAK.Code != http.StatusUnauthorized {
			t.Fatalf("revoked API key HTTP=%d, want 401", recAK.Code)
		}
	})

	t.Run("boundary-observer-verifies-revoked-device-and-api-key-in-db", func(t *testing.T) {
		if env.Observer.Count(t, env.Observer.Table("pangolin_deviceauth", "devices"), "id='"+dev.ID+"' AND revoked=1") != 1 {
			t.Fatal("Observer expected revoked device")
		}
		if env.Observer.Count(t, env.Observer.Table("pangolin_security", "api_keys"), "id='"+issued.Key.ID+"' AND revoked_at IS NOT NULL") != 1 {
			t.Fatal("Observer expected revoked api_key")
		}
		if _, err := devSvc.IssueChallenge(context.Background(), dev.ID); !errors.Is(err, deviceauth.ErrRevoked) {
			t.Fatalf("IssueChallenge after revoke err = %v, want ErrRevoked", err)
		}
	})
}
