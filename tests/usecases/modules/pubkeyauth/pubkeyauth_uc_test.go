package pubkeyauth_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pubkeyauthdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupPubKeyAuth(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*pubkeyauth.Service, *modid.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore, *atomic.Int64) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.IdentityMigration(env.Engine),
		ucharness.PubKeyAuthMigration(env.Engine),
	)
	idStore, err := identitydb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("identitydb.NewStore: %v", err)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}), keyring.WithClock(clk))
	if err != nil {
		t.Fatalf("keyring.NewManager: %v", err)
	}
	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Issuer:         "https://uc.example.com",
		Audience:       "uc-api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("identity.NewService: %v", err)
	}
	store, err := pubkeyauthdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("pubkeyauthdb.NewStore: %v", err)
	}
	var revoked atomic.Int64
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    store,
		Accounts: idSvc,
		Protocol: pubkeyauth.Protocol{
			Audience:        "https://uc.example.com",
			ChallengeDomain: "uc-pubkey-challenge-v2",
			RequestDomain:   "uc-pubkey-request-v1",
			Headers: pubkeyauth.HeaderNames{
				KeyID:     "X-UC-Key-Id",
				Challenge: "X-UC-Challenge",
				Signature: "X-UC-Signature",
			},
		},
		EnrollmentTTL:      5 * time.Minute,
		ConfirmTTL:         2 * time.Minute,
		ChallengeTTL:       time.Minute,
		MaxConfirmAttempts: 3,
		Clock:              clk,
		OnRevoked:          func(context.Context, string, string) { revoked.Add(1) },
	})
	if err != nil {
		t.Fatalf("pubkeyauth.NewService: %v", err)
	}
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(pubkeyauth.RegisterPermissions),
		policy.DefinitionProviderFunc(modid.RegisterPermissions),
	)
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	return svc, idSvc, ucharness.NewActors(t, env), authz, gStore, &revoked
}

func grantPubKeyManage(actors *ucharness.Actors, t *testing.T, gStore *policy.MemoryGrantStore, tenant, user string) context.Context {
	t.Helper()
	ctx := actors.AsUser(t, tenant, user)
	for _, perm := range []string{pubkeyauth.PermissionManage, modid.PermissionAccountsManage} {
		_ = gStore.SetGrant(context.Background(), policy.Grant{
			Scope:       scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant},
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: user, Kind: "user"}),
			Permission:  perm,
			Decision:    policy.Allow,
		})
	}
	return ctx
}

func TestUC_PKA_01_OutOfBandEnrollmentRFC10027ConfirmationAndSignedRequests(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, idSvc, actors, authz, gStore, revoked := setupPubKeyAuth(t, env, clk)
		aliceAcc, err := idSvc.Register(context.Background(), modid.RegisterRequest{
			TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
		})
		if err != nil {
			t.Fatalf("Register alice: %v", err)
		}
		aliceCtx := grantPubKeyManage(actors, t, gStore, "t-alpha", aliceAcc.ID)
		adminCtx := grantPubKeyManage(actors, t, gStore, "t-alpha", "admin")

		var activeKeyID string
		var activePub ed25519.PublicKey
		var activePriv ed25519.PrivateKey

		t.Run("happy-out-of-band-enrollment-rfc10027-confirmation-and-signed-http", func(t *testing.T) {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			activePub, activePriv = pub, priv
			enr, err := svc.StartEnrollment(context.Background(), pubkeyauth.StartEnrollmentRequest{
				TenantID: "t-alpha", PublicKey: pub, Hostname: "uc-cli", Label: "CLI", RegisteredFrom: "203.0.113.5", RegisteredFromTrusted: true,
			})
			if err != nil || enr.Status != pubkeyauth.StatusPending {
				t.Fatalf("StartEnrollment: (%+v, %v)", enr, err)
			}
			appr, err := svc.ApproveEnrollment(aliceCtx, authz, pubkeyauth.ApproveEnrollmentRequest{
				Handle: enr.Handle, RequireConfirmCode: true,
			})
			if err != nil || appr.Status != pubkeyauth.StatusAwaitingConfirmation || appr.ConfirmCode == "" {
				t.Fatalf("ApproveEnrollment: (%+v, %v)", appr, err)
			}
			conf, err := svc.ConfirmEnrollment(context.Background(), enr.Handle, appr.ConfirmCode)
			if err != nil || conf.Status != pubkeyauth.StatusApproved {
				t.Fatalf("ConfirmEnrollment: (%+v, %v)", conf, err)
			}
			activeKeyID = conf.KeyID

			ch, err := svc.IssueChallenge(context.Background(), activeKeyID)
			if err != nil {
				t.Fatalf("IssueChallenge: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/deploy?env=prod", bytes.NewReader([]byte(`{"ok":true}`)))
			if err := svc.Protocol().SignHTTPRequest(req, activeKeyID, ch.Challenge, priv); err != nil {
				t.Fatalf("SignHTTPRequest: %v", err)
			}
			if _, res, err := svc.VerifyHTTPRequest(context.Background(), req); err != nil || res.Principal.ID != aliceAcc.ID {
				t.Fatalf("VerifyHTTPRequest: (%+v, %v)", res, err)
			}
			if _, _, err := svc.VerifyHTTPRequest(context.Background(), req); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
				t.Fatalf("replayed signed request = %v, want ErrReplayDetected", err)
			}
		})

		t.Run("negative-suspended-owner-blocked-across-all-paths-until-reactivated", func(t *testing.T) {
			preCh, err := svc.IssueChallenge(context.Background(), activeKeyID)
			if err != nil {
				t.Fatalf("pre-suspend IssueChallenge: %v", err)
			}
			preSig, err := svc.Protocol().SignChallenge(activeKeyID, preCh.Challenge, activePriv)
			if err != nil {
				t.Fatalf("SignChallenge: %v", err)
			}
			preReq := httptest.NewRequest(http.MethodPost, "/v1/admin/deploy", bytes.NewReader([]byte(`{"ok":true}`)))
			_ = svc.Protocol().SignHTTPRequest(preReq, activeKeyID, preCh.Challenge, activePriv)

			beforeKey, err := svc.GetKey(adminCtx, authz, activeKeyID)
			if err != nil || beforeKey.LastUsedAt == nil {
				t.Fatalf("before GetKey: (%+v, %v)", beforeKey, err)
			}
			clk.Advance(10 * time.Second)
			if _, err := idSvc.SuspendAccount(adminCtx, authz, aliceAcc.ID, "uc suspension"); err != nil {
				t.Fatalf("SuspendAccount: %v", err)
			}
			if _, _, err := svc.VerifyChallenge(context.Background(), activeKeyID, preCh.Challenge, preSig); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
				t.Fatalf("suspended VerifyChallenge = %v", err)
			}
			if _, _, err := svc.VerifyHTTPRequest(context.Background(), preReq); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
				t.Fatalf("suspended VerifyHTTPRequest = %v", err)
			}
			if _, err := svc.IssueChallenge(context.Background(), activeKeyID); !errors.Is(err, pubkeyauth.ErrOwnerInactive) || !errors.Is(err, modid.ErrAccountSuspended) {
				t.Fatalf("suspended IssueChallenge = %v", err)
			}
			afterKey, err := svc.GetKey(adminCtx, authz, activeKeyID)
			if err != nil || afterKey.LastUsedAt == nil || !afterKey.LastUsedAt.Equal(*beforeKey.LastUsedAt) {
				t.Fatalf("suspended verify mutated LastUsedAt: before=%v after=%v err=%v", beforeKey.LastUsedAt, afterKey.LastUsedAt, err)
			}
			if _, err := idSvc.ActivateAccount(adminCtx, authz, aliceAcc.ID); err != nil {
				t.Fatalf("ActivateAccount: %v", err)
			}
			if _, _, err := svc.VerifyChallenge(context.Background(), activeKeyID, preCh.Challenge, preSig); err != nil {
				t.Fatalf("reactivated VerifyChallenge = %v", err)
			}
		})

		t.Run("negative-wrong-code-attempts-left-and-revoked-key-fail-closed", func(t *testing.T) {
			pub2, _, _ := ed25519.GenerateKey(rand.Reader)
			enr2, err := svc.StartEnrollment(context.Background(), pubkeyauth.StartEnrollmentRequest{
				TenantID: "t-alpha", PublicKey: pub2, Hostname: "uc-cli-2",
			})
			if err != nil {
				t.Fatalf("StartEnrollment 2: %v", err)
			}
			if _, err := svc.ApproveEnrollment(aliceCtx, authz, pubkeyauth.ApproveEnrollmentRequest{
				Handle: enr2.Handle, RequireConfirmCode: true,
			}); err != nil {
				t.Fatalf("ApproveEnrollment 2: %v", err)
			}
			_, err = svc.ConfirmEnrollment(context.Background(), enr2.Handle, "BAD-CODE")
			var ce *pubkeyauth.InvalidCodeError
			if !errors.Is(err, pubkeyauth.ErrInvalidCode) || !errors.As(err, &ce) || ce.AttemptsLeft != 2 {
				t.Fatalf("wrong confirm code = %v, want AttemptsLeft=2", err)
			}
			if err := svc.RevokeKey(aliceCtx, authz, activeKeyID); err != nil || revoked.Load() != 1 {
				t.Fatalf("RevokeKey: err=%v revoked=%d", err, revoked.Load())
			}
			if _, err := svc.IssueChallenge(context.Background(), activeKeyID); !errors.Is(err, pubkeyauth.ErrRevoked) {
				t.Fatalf("IssueChallenge after revoke = %v, want ErrRevoked", err)
			}
		})

		t.Run("boundary-manual-import-and-dual-proof-key-rotation", func(t *testing.T) {
			_ = activePub
			_ = activePriv
			impPub, impPriv, _ := ed25519.GenerateKey(rand.Reader)
			imported, err := svc.ImportKey(aliceCtx, authz, pubkeyauth.ImportKeyRequest{
				PublicKey: impPub, Hostname: "manual-box", Label: "Imported",
			})
			if err != nil || imported.ID == "" {
				t.Fatalf("ImportKey: (%+v, %v)", imported, err)
			}
			newPub, newPriv, _ := ed25519.GenerateKey(rand.Reader)
			proto := svc.Protocol()
			oldProof := ed25519.Sign(impPriv, proto.RotationPayload(imported.ID, pubkeyauth.PublicKeyFingerprint(newPub)))
			newProof := ed25519.Sign(newPriv, proto.RotationPayload(imported.ID, imported.Fingerprint))
			rotated, err := svc.RotateKey(context.Background(), imported.ID, newPub, oldProof, newProof)
			if err != nil || rotated.Fingerprint != pubkeyauth.PublicKeyFingerprint(newPub) {
				t.Fatalf("RotateKey: (%+v, %v)", rotated, err)
			}
		})
	})
}
