package deviceauth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	deviceauthdb "github.com/pangolin-framework/pangolin/modules/deviceauth/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupDeviceAuth(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*deviceauth.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore, *atomic.Int64) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.DeviceAuthMigration(env.Engine),
	)
	store, err := deviceauthdb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("deviceauthdb.NewStore: %v", err)
	}
	var revoked atomic.Int64
	svc, err := deviceauth.NewService(deviceauth.Config{
		Store:              store,
		ApprovalBaseURL:    "https://app.example.com/device/approve",
		RegistrationTTL:    5 * time.Minute,
		ChallengeTTL:       time.Minute,
		ReplayWindow:       30 * time.Second,
		MaxBodyBytes:       64 * 1024,
		MaxConfirmAttempts: 3,
		Clock:              clk.Now,
		OnRevoked:          func(context.Context, string, string) { revoked.Add(1) },
	})
	if err != nil {
		t.Fatalf("deviceauth.NewService: %v", err)
	}
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(deviceauth.RegisterPermissions))
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	return svc, ucharness.NewActors(t, env), authz, gStore, &revoked
}

func grantDeviceManage(actors *ucharness.Actors, t *testing.T, gStore *policy.MemoryGrantStore, tenant, user string) context.Context {
	t.Helper()
	ctx := actors.AsUser(t, tenant, user)
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope:       scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant},
		Provider:    policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: user, Kind: "user"}),
		Permission:  deviceauth.PermissionManage,
		Decision:    policy.Allow,
	})
	return ctx
}

func TestUC_DVA_01_DeviceRegistrationApprovalAndActivation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, actors, authz, gStore, _ := setupDeviceAuth(t, env, clk)
		aliceCtx := grantDeviceManage(actors, t, gStore, "t-alpha", "alice")
		devTbl := env.Observer.Table("pangolin_deviceauth", "devices")

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		var dev deviceauth.Device

		t.Run("happy-start-registration-approve-with-code-and-challenge-login", func(t *testing.T) {
			reg, err := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
				TenantID: "t-alpha", DeviceName: "laptop-1", PublicKey: pub, RequireConfirmCode: true,
			})
			if err != nil || reg.ConfirmCode == "" || reg.ApprovalURL == "" || reg.Status != "pending" {
				t.Fatalf("StartRegistration: (%+v, %v)", reg, err)
			}
			dev, err = svc.ApproveRegistration(aliceCtx, authz, reg.ID, reg.ConfirmCode)
			if err != nil || dev.ID == "" {
				t.Fatalf("ApproveRegistration: (%+v, %v)", dev, err)
			}
			polled, err := svc.PollRegistration(context.Background(), reg.ID)
			if err != nil || polled.Status != "approved" || polled.DeviceID != dev.ID {
				t.Fatalf("PollRegistration: (%+v, %v)", polled, err)
			}
			if env.Observer.Count(t, devTbl, "id='"+dev.ID+"' AND tenant_id='t-alpha'") != 1 {
				t.Fatal("device not persisted in DB")
			}

			ch, err := svc.IssueChallenge(context.Background(), dev.ID)
			if err != nil {
				t.Fatalf("IssueChallenge: %v", err)
			}
			sig := deviceauth.SignChallenge(ch, priv)
			verifiedDev, res, err := svc.VerifyChallenge(context.Background(), ch.ID, sig)
			if err != nil || verifiedDev.ID != dev.ID || res.Principal.ID != "alice" {
				t.Fatalf("VerifyChallenge: (%+v, %+v, %v)", verifiedDev, res, err)
			}
		})

		t.Run("negative-approve-without-manage-permission-denied", func(t *testing.T) {
			pub2, _, _ := ed25519.GenerateKey(rand.Reader)
			reg2, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
				TenantID: "t-alpha", DeviceName: "laptop-2", PublicKey: pub2,
			})
			bobCtx := actors.AsUser(t, "t-alpha", "bob")
			if _, err := svc.ApproveRegistration(bobCtx, authz, reg2.ID, ""); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("unauthorized ApproveRegistration err = %v, want ErrDenied", err)
			}
		})

		t.Run("boundary-invalid-public-key-rejected-at-start", func(t *testing.T) {
			if _, err := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
				TenantID: "t-alpha", DeviceName: "bad", PublicKey: []byte("too-short"),
			}); !errors.Is(err, deviceauth.ErrInvalid) {
				t.Fatalf("short pubkey err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_DVA_02_ConfirmCodeErrorsExpiryAndBruteForceLimit(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "dva_02")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, _ := setupDeviceAuth(t, env, clk)
	aliceCtx := grantDeviceManage(actors, t, gStore, "t-alpha", "alice")

	t.Run("negative-wrong-confirm-code-exceeds-max-attempts-locks-registration", func(t *testing.T) {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		reg, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
			TenantID: "t-alpha", DeviceName: "brute-dev", PublicKey: pub, RequireConfirmCode: true,
		})
		for i := 0; i < 3; i++ {
			if _, err := svc.ApproveRegistration(aliceCtx, authz, reg.ID, "000000"); err == nil {
				t.Fatalf("wrong confirm code #%d unexpectedly succeeded", i)
			}
		}
		// Even the REAL code must fail once brute-force limit (MaxConfirmAttempts=3) is exhausted!
		if _, err := svc.ApproveRegistration(aliceCtx, authz, reg.ID, reg.ConfirmCode); err == nil {
			t.Fatal("expected registration to be rejected after MaxConfirmAttempts exceeded")
		}
	})

	t.Run("negative-expired-registration-rejected", func(t *testing.T) {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		reg, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
			TenantID: "t-alpha", DeviceName: "exp-dev", PublicKey: pub, RequireConfirmCode: true,
		})
		clk.Advance(10 * time.Minute)
		if _, err := svc.ApproveRegistration(aliceCtx, authz, reg.ID, reg.ConfirmCode); !errors.Is(err, deviceauth.ErrExpired) {
			t.Fatalf("expired ApproveRegistration err = %v, want ErrExpired", err)
		}
	})

	t.Run("happy-valid-code-before-limit-activates-device", func(t *testing.T) {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		reg, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
			TenantID: "t-alpha", DeviceName: "ok-dev", PublicKey: pub, RequireConfirmCode: true,
		})
		dev, err := svc.ApproveRegistration(aliceCtx, authz, reg.ID, reg.ConfirmCode)
		if err != nil || dev.ID == "" {
			t.Fatalf("ApproveRegistration: (%+v, %v)", dev, err)
		}
	})
}

func TestUC_DVA_03_SignedHTTPRequestVerificationReplayAndClockSkew(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "dva_03")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, _ := setupDeviceAuth(t, env, clk)
	aliceCtx := grantDeviceManage(actors, t, gStore, "t-alpha", "alice")

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	reg, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
		TenantID: "t-alpha", DeviceName: "cli-1", PublicKey: pub,
	})
	dev, err := svc.ApproveRegistration(aliceCtx, authz, reg.ID, "")
	if err != nil {
		t.Fatalf("ApproveRegistration: %v", err)
	}

	var signedReq *http.Request
	t.Run("happy-valid-signed-http-request-passes", func(t *testing.T) {
		signedReq = httptest.NewRequest(http.MethodPost, "/api/v1/deploy", strings.NewReader(`{"env":"prod"}`))
		if err := deviceauth.SignHTTPRequest(signedReq, dev.ID, priv, clk.Now()); err != nil {
			t.Fatalf("SignHTTPRequest: %v", err)
		}
		gotDev, err := svc.VerifyHTTPRequest(context.Background(), signedReq)
		if err != nil || gotDev.ID != dev.ID {
			t.Fatalf("VerifyHTTPRequest: (%+v, %v)", gotDev, err)
		}
	})

	t.Run("negative-replay-same-signed-request-rejected", func(t *testing.T) {
		if _, err := svc.VerifyHTTPRequest(context.Background(), signedReq); !errors.Is(err, deviceauth.ErrReplayDetected) {
			t.Fatalf("replay err = %v, want ErrReplayDetected", err)
		}
	})

	t.Run("boundary-clock-skew-exceeded-and-tampered-body-rejected", func(t *testing.T) {
		// Stale timestamp beyond ReplayWindow (30s)
		oldReq := httptest.NewRequest(http.MethodPost, "/api/v1/deploy", strings.NewReader(`{"env":"prod"}`))
		_ = deviceauth.SignHTTPRequest(oldReq, dev.ID, priv, clk.Now().Add(-time.Minute))
		if _, err := svc.VerifyHTTPRequest(context.Background(), oldReq); err == nil {
			t.Fatal("expected request beyond clock skew to fail")
		}

		// Tampered body after signing
		tamperReq := httptest.NewRequest(http.MethodPost, "/api/v1/deploy", strings.NewReader(`{"env":"prod"}`))
		_ = deviceauth.SignHTTPRequest(tamperReq, dev.ID, priv, clk.Now())
		tamperReq.Body = http.NoBody
		if _, err := svc.VerifyHTTPRequest(context.Background(), tamperReq); !errors.Is(err, deviceauth.ErrInvalidSig) {
			t.Fatalf("tampered body err = %v, want ErrInvalidSig", err)
		}
	})
}

func TestUC_DVA_05_RevokedDeviceRejectsChallengeAndHTTPRequests(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "dva_05")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, revoked := setupDeviceAuth(t, env, clk)
	aliceCtx := grantDeviceManage(actors, t, gStore, "t-alpha", "alice")

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	reg, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
		TenantID: "t-alpha", DeviceName: "rev-dev", PublicKey: pub,
	})
	dev, _ := svc.ApproveRegistration(aliceCtx, authz, reg.ID, "")

	t.Run("happy-active-device-signs-successfully-before-revoke", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		_ = deviceauth.SignHTTPRequest(req, dev.ID, priv, clk.Now())
		if _, err := svc.VerifyHTTPRequest(context.Background(), req); err != nil {
			t.Fatalf("pre-revoke VerifyHTTPRequest: %v", err)
		}
	})

	t.Run("negative-revoked-device-rejects-http-and-challenge", func(t *testing.T) {
		if err := svc.Revoke(aliceCtx, authz, dev.ID); err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		if revoked.Load() != 1 {
			t.Fatalf("OnRevoked=%d, want 1", revoked.Load())
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
		_ = deviceauth.SignHTTPRequest(req, dev.ID, priv, clk.Now())
		if _, err := svc.VerifyHTTPRequest(context.Background(), req); !errors.Is(err, deviceauth.ErrRevoked) {
			t.Fatalf("post-revoke HTTP err = %v, want ErrRevoked", err)
		}
		if _, err := svc.IssueChallenge(context.Background(), dev.ID); !errors.Is(err, deviceauth.ErrRevoked) {
			t.Fatalf("post-revoke Challenge err = %v, want ErrRevoked", err)
		}
	})

	t.Run("boundary-cross-tenant-revoke-cannot-revoke-alpha-device", func(t *testing.T) {
		pub2, _, _ := ed25519.GenerateKey(rand.Reader)
		reg2, _ := svc.StartRegistration(context.Background(), deviceauth.StartRegistrationRequest{
			TenantID: "t-alpha", DeviceName: "alpha-2", PublicKey: pub2,
		})
		dev2, _ := svc.ApproveRegistration(aliceCtx, authz, reg2.ID, "")
		betaCtx := grantDeviceManage(actors, t, gStore, "t-beta", "bob")
		if err := svc.Revoke(betaCtx, authz, dev2.ID); err == nil {
			t.Fatal("expected cross-tenant Revoke to fail")
		}
	})
}
