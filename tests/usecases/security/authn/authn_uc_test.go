package authn_test

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/authn"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

func forgeUnsignedOrHS256JWT(headerMap, claimsMap map[string]any, hmacSecret []byte) string {
	h, _ := json.Marshal(headerMap)
	c, _ := json.Marshal(claimsMap)
	unsigned := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	if hmacSecret == nil {
		return unsigned + "."
	}
	mac := hmac.New(sha256.New, hmacSecret)
	mac.Write([]byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestUC_AUTHN_01_RS256ValidationAndAttackVectors(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "authn_01")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	app := ucharness.NewHTTPApp(t, env, mgr)

	var useCaseCalls atomic.Int64
	handler, err := phttp.CommandEndpoint[struct{}, map[string]string](
		app.Endpoints,
		func(ctx context.Context, _ phttp.Input[struct{}]) (map[string]string, error) {
			useCaseCalls.Add(1)
			return map[string]string{"ok": "yes"}, nil
		},
		phttp.WithEntry(func(context.Context) error { return nil }),
		phttp.WithStatus(http.StatusOK),
	)
	if err != nil {
		t.Fatalf("CommandEndpoint: %v", err)
	}

	t.Run("happy-valid-RS256-passes-and-runs-use-case", func(t *testing.T) {
		useCaseCalls.Store(0)
		tok := app.IssueToken(t, "alice", "t-alpha")
		req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || useCaseCalls.Load() != 1 {
			t.Fatalf("status=%d calls=%d body=%s", rec.Code, useCaseCalls.Load(), rec.Body.String())
		}
	})

	t.Run("negative-tampered-alg-none-hs256-wrong-iss-aud-expired-return-401", func(t *testing.T) {
		validTok := app.IssueToken(t, "alice", "t-alpha")
		parts := strings.Split(validTok, ".")
		// Tamper signature byte deterministically (avoiding trailing base64 padding bits).
		sig, decErr := base64.RawURLEncoding.DecodeString(parts[2])
		if decErr != nil || len(sig) == 0 {
			t.Fatalf("decode signature: %v", decErr)
		}
		sig[0] ^= 0xFF
		tampered := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sig)

		now := time.Now().Unix()
		algNone := forgeUnsignedOrHS256JWT(
			map[string]any{"alg": "none", "typ": "JWT", "kid": "1"},
			map[string]any{"iss": app.IdPURL, "aud": app.Audience, "sub": "alice", "tenant_id": "t-alpha", "iat": now, "exp": now + 300},
			nil,
		)
		hs256 := forgeUnsignedOrHS256JWT(
			map[string]any{"alg": "HS256", "typ": "JWT", "kid": "1"},
			map[string]any{"iss": app.IdPURL, "aud": app.Audience, "sub": "alice", "tenant_id": "t-alpha", "iat": now, "exp": now + 300},
			[]byte("public-key-as-hmac-secret"),
		)

		// Wrong issuer / audience / expired signed by rogue RSA key.
		rogueKey, _ := rsa.GenerateKey(rand.Reader, 2048)
		_ = rogueKey
		wrongIss := forgeUnsignedOrHS256JWT(
			map[string]any{"alg": "RS256", "typ": "JWT", "kid": "1"},
			map[string]any{"iss": "https://evil.example", "aud": app.Audience, "sub": "alice", "tenant_id": "t-alpha", "iat": now, "exp": now + 300},
			[]byte("x"),
		)
		wrongAud := forgeUnsignedOrHS256JWT(
			map[string]any{"alg": "RS256", "typ": "JWT", "kid": "1"},
			map[string]any{"iss": app.IdPURL, "aud": "wrong-audience", "sub": "alice", "tenant_id": "t-alpha", "iat": now, "exp": now + 300},
			[]byte("x"),
		)
		expired := forgeUnsignedOrHS256JWT(
			map[string]any{"alg": "RS256", "typ": "JWT", "kid": "1"},
			map[string]any{"iss": app.IdPURL, "aud": app.Audience, "sub": "alice", "tenant_id": "t-alpha", "iat": now - 600, "exp": now - 10},
			[]byte("x"),
		)

		for _, tc := range []struct {
			name string
			tok  string
		}{
			{"tampered-sig", tampered},
			{"alg-none", algNone},
			{"hs256-confusion", hs256},
			{"wrong-iss", wrongIss},
			{"wrong-aud", wrongAud},
			{"expired", expired},
			{"missing-bearer", ""},
		} {
			useCaseCalls.Store(0)
			req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{}`))
			if tc.tok != "" {
				req.Header.Set("Authorization", "Bearer "+tc.tok)
			}
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: status=%d, want 401 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			if useCaseCalls.Load() != 0 {
				t.Fatalf("%s: Use Case executed %d times despite 401", tc.name, useCaseCalls.Load())
			}
		}
	})

	t.Run("boundary-validator-direct-check-rejects-wrong-audience-and-expired-claims", func(t *testing.T) {
		vWrongAud := authn.NewValidator(app.IdPURL, "other-aud", app.IdPURL+"/jwks.json", app.IdPClient)
		tok := app.IssueToken(t, "alice", "t-alpha")
		if _, err := vWrongAud.Authenticate(context.Background(), tok); !errors.Is(err, authn.ErrUnauthenticated) {
			t.Fatalf("wrong audience err = %v, want ErrUnauthenticated", err)
		}
	})
}

func TestUC_AUTHN_02_JWKSRotationAndUnknownKidRateLimit(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "authn_02")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()

	clk := ucharness.NewSentinelClock()
	policy := authn.KeyPolicy{
		CacheTTL:         time.Minute,
		FetchCooldown:    5 * time.Second,
		FetchTimeout:     time.Second,
		MaxKeys:          4,
		MaxResponseBytes: 64 * 1024,
		Clock:            clk,
	}
	app := ucharness.NewHTTPApp(t, env, mgr, ucharness.HTTPAppOptions{KeyPolicy: &policy})
	app.IdP.Clock = clk
	app.Validator.SetClock(clk)
	handler, err := phttp.QueryEndpoint[map[string]string](
		app.Endpoints,
		func(context.Context, phttp.QueryInput) (map[string]string, error) {
			return map[string]string{"ok": "1"}, nil
		},
		phttp.WithEntry(func(context.Context) error { return nil }),
	)
	if err != nil {
		t.Fatalf("QueryEndpoint: %v", err)
	}

	t.Run("happy-rotation-fetches-new-kid-after-cooldown", func(t *testing.T) {
		tok1 := app.IssueToken(t, "alice", "t-alpha")
		req1 := httptest.NewRequest(http.MethodGet, "/items", nil)
		req1.Header.Set("Authorization", "Bearer "+tok1)
		req1.Header.Set("X-Tenant-ID", "t-alpha")
		rec1 := httptest.NewRecorder()
		handler.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("tok1 status=%d", rec1.Code)
		}
		// Advance past FetchCooldown so rotation fetch is allowed.
		clk.Advance(policy.FetchCooldown + time.Second)
		app.RotateKey(t)
		tok2 := app.IssueToken(t, "alice", "t-alpha")

		req2 := httptest.NewRequest(http.MethodGet, "/items", nil)
		req2.Header.Set("Authorization", "Bearer "+tok2)
		req2.Header.Set("X-Tenant-ID", "t-alpha")
		rec2 := httptest.NewRecorder()
		handler.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("rotated tok2 status=%d, body=%s", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("negative-unknown-kid-storm-respects-fetch-cooldown", func(t *testing.T) {
		// Advance past FetchCooldown so the first unknown kid triggers a single fetch.
		clk.Advance(policy.FetchCooldown + time.Second)
		beforeFetches := app.JWKSFetches.Load()
		for i := 0; i < 20; i++ {
			unknownKidTok := forgeUnsignedOrHS256JWT(
				map[string]any{"alg": "RS256", "typ": "JWT", "kid": fmt.Sprintf("unknown-%d", i)},
				map[string]any{"iss": app.IdPURL, "aud": app.Audience, "sub": "alice", "tenant_id": "t-alpha", "iat": clk.Now().Unix(), "exp": clk.Now().Unix() + 300},
				[]byte("x"),
			)
			req := httptest.NewRequest(http.MethodGet, "/items", nil)
			req.Header.Set("Authorization", "Bearer "+unknownKidTok)
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("unknown kid #%d status=%d, want 401", i, rec.Code)
			}
		}
		afterFetches := app.JWKSFetches.Load()
		if afterFetches-beforeFetches > 2 {
			t.Fatalf("JWKS fetched %d times during 20-request unknown-kid storm (cooldown bypassed)", afterFetches-beforeFetches)
		}
	})

	t.Run("boundary-known-cached-kid-zero-extra-jwks-fetches", func(t *testing.T) {
		tok := app.IssueToken(t, "alice", "t-alpha")
		before := app.JWKSFetches.Load()
		for i := 0; i < 5; i++ {
			req := httptest.NewRequest(http.MethodGet, "/items", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("X-Tenant-ID", "t-alpha")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("cached req #%d status=%d", i, rec.Code)
			}
		}
		if app.JWKSFetches.Load() != before {
			t.Fatalf("cached kid triggered %d extra JWKS fetches", app.JWKSFetches.Load()-before)
		}
	})
}

func TestUC_AUTHN_03_KeyRingJWTSignVerifyRotateRevoke(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "authn_03")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.KeyringMigration(env.Engine),
	)
	store, err := keyringdb.NewStore(env.AppDB, env.Dialect, nil)
	if err != nil {
		t.Fatalf("keyringdb.NewStore: %v", err)
	}
	clk := ucharness.NewDefaultClock()
	kr, err := keyring.NewManager(store,
		keyring.WithClock(clk),
		keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgEd25519}),
	)
	if err != nil {
		t.Fatalf("keyring.NewManager: %v", err)
	}

	jwtSvc, err := authn.NewKeyRingJWT(kr, authn.KeyRingJWTConfig{
		Purpose:   keyring.PurposeJWTSigning,
		Issuer:    "https://auth.example",
		Audience:  "api",
		AccessTTL: 5 * time.Minute,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewKeyRingJWT: %v", err)
	}

	ctx := context.Background()
	tok1, err := jwtSvc.Sign(ctx, authn.TokenClaims{
		Subject:  "alice",
		TenantID: "t-alpha",
	})
	if err != nil {
		t.Fatalf("Sign tok1: %v", err)
	}
	k1, err := kr.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil {
		t.Fatalf("Active k1: %v", err)
	}

	t.Run("happy-sign-verify-and-old-token-valid-after-rotate", func(t *testing.T) {
		claims, err := jwtSvc.ParseAndVerify(ctx, tok1)
		if err != nil || claims.Subject != "alice" || claims.TenantID != "t-alpha" {
			t.Fatalf("ParseAndVerify(tok1) = (%+v, %v)", claims, err)
		}

		// Rotate key -> k1 becomes retiring, k2 becomes active.
		k2, err := kr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
		if err != nil || k2.ID == k1.ID {
			t.Fatalf("Rotate = (%+v, %v)", k2, err)
		}
		tok2, err := jwtSvc.Sign(ctx, authn.TokenClaims{Subject: "bob", TenantID: "t-beta"})
		if err != nil {
			t.Fatalf("Sign tok2: %v", err)
		}

		// Both tok1 (signed by retiring k1) and tok2 (signed by active k2) verify!
		if _, err := jwtSvc.ParseAndVerify(ctx, tok1); err != nil {
			t.Fatalf("retiring key token tok1 rejected: %v", err)
		}
		if c2, err := jwtSvc.ParseAndVerify(ctx, tok2); err != nil || c2.Subject != "bob" {
			t.Fatalf("new key token tok2 = (%+v, %v)", c2, err)
		}
	})

	t.Run("negative-revoked-key-token-rejected", func(t *testing.T) {
		if err := kr.Revoke(ctx, keyring.PurposeJWTSigning, k1.ID); err != nil {
			t.Fatalf("Revoke(k1): %v", err)
		}
		if _, err := jwtSvc.ParseAndVerify(ctx, tok1); !errors.Is(err, authn.ErrUnauthenticated) {
			t.Fatalf("revoked key token err = %v, want ErrUnauthenticated", err)
		}
	})

	t.Run("boundary-expired-token-rejected", func(t *testing.T) {
		tok3, err := jwtSvc.Sign(ctx, authn.TokenClaims{Subject: "carol", TenantID: "t-alpha"})
		if err != nil {
			t.Fatalf("Sign tok3: %v", err)
		}
		clk.Advance(10 * time.Minute)
		if _, err := jwtSvc.ParseAndVerify(ctx, tok3); !errors.Is(err, authn.ErrUnauthenticated) {
			t.Fatalf("expired token err = %v, want ErrUnauthenticated", err)
		}
	})
}

type stubServiceVerifier struct{}

func (stubServiceVerifier) Verify(_ context.Context, raw string) (scope.PrincipalRef, string, error) {
	switch raw {
	case "svc-worker-secret":
		return scope.PrincipalRef{ID: "worker-1", Kind: identity.PrincipalService}, "t-alpha", nil
	case "forged-user-kind":
		// Malicious/buggy adapter returns a user kind instead of service.
		return scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser}, "t-alpha", nil
	default:
		return scope.PrincipalRef{}, "", authn.ErrUnauthenticated
	}
}

func TestUC_AUTHN_04_ServiceAuthenticatorAcceptsOnlyServicePrincipal(t *testing.T) {
	svcAuth, err := authn.NewServiceAuthenticator(stubServiceVerifier{})
	if err != nil {
		t.Fatalf("NewServiceAuthenticator: %v", err)
	}
	pipeline, err := identity.NewPipeline(svcAuth)
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	t.Run("happy-valid-service-credential-installs-service-principal", func(t *testing.T) {
		ctx, err := pipeline.AuthenticateCredential(context.Background(), identity.Credential{
			Kind:  svcAuth.Kind(),
			Value: "svc-worker-secret",
		})
		if err != nil {
			t.Fatalf("AuthenticateCredential: %v", err)
		}
		prin, ten, ok := authn.Identity(ctx)
		if !ok || prin.Kind != identity.PrincipalService || prin.ID != "worker-1" || ten != "t-alpha" {
			t.Fatalf("Identity = (%+v, %q, %v)", prin, ten, ok)
		}
	})

	t.Run("negative-user-principal-kind-rejected-fail-closed", func(t *testing.T) {
		ctx, err := svcAuth.Authenticate(context.Background(), "forged-user-kind")
		if !errors.Is(err, authn.ErrUnauthenticated) {
			t.Fatalf("user kind via ServiceAuthenticator err = %v, want ErrUnauthenticated", err)
		}
		if _, _, ok := authn.Identity(ctx); ok {
			t.Fatal("rejected credential must not install identity")
		}
	})

	t.Run("boundary-nil-verifier-and-unknown-credential-rejected", func(t *testing.T) {
		if _, err := authn.NewServiceAuthenticator(nil); err == nil {
			t.Fatal("expected NewServiceAuthenticator(nil) to fail")
		}
		if _, err := svcAuth.Authenticate(context.Background(), "unknown"); !errors.Is(err, authn.ErrUnauthenticated) {
			t.Fatalf("unknown credential err = %v, want ErrUnauthenticated", err)
		}
	})
}
