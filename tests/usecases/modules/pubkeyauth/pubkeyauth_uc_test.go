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

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pubkeyauthdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupPubKeyAuth(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*pubkeyauth.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore, *atomic.Int64) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.PubKeyAuthMigration(env.Engine),
	)
	store, err := pubkeyauthdb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("pubkeyauthdb.NewStore: %v", err)
	}
	var revoked atomic.Int64
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store: store,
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
		Clock:              clk.Now,
		OnRevoked:          func(context.Context, string, string) { revoked.Add(1) },
	})
	if err != nil {
		t.Fatalf("pubkeyauth.NewService: %v", err)
	}
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(pubkeyauth.RegisterPermissions))
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	return svc, ucharness.NewActors(t, env), authz, gStore, &revoked
}

func grantPubKeyManage(actors *ucharness.Actors, t *testing.T, gStore *policy.MemoryGrantStore, tenant, user string) context.Context {
	t.Helper()
	ctx := actors.AsUser(t, tenant, user)
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope:       scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant},
		Provider:    policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: user, Kind: "user"}),
		Permission:  pubkeyauth.PermissionManage,
		Decision:    policy.Allow,
	})
	return ctx
}

func TestUC_PKA_01_OutOfBandEnrollmentRFC10027ConfirmationAndSignedRequests(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, actors, authz, gStore, revoked := setupPubKeyAuth(t, env, clk)
		aliceCtx := grantPubKeyManage(actors, t, gStore, "t-alpha", "alice")

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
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
		_, err = svc.ConfirmEnrollment(context.Background(), enr.Handle, "BAD-CODE")
		var ce *pubkeyauth.InvalidCodeError
		if !errors.Is(err, pubkeyauth.ErrInvalidCode) || !errors.As(err, &ce) || ce.AttemptsLeft != 2 {
			t.Fatalf("wrong confirm code = %v, want AttemptsLeft=2", err)
		}
		conf, err := svc.ConfirmEnrollment(context.Background(), enr.Handle, appr.ConfirmCode)
		if err != nil || conf.Status != pubkeyauth.StatusApproved {
			t.Fatalf("ConfirmEnrollment: (%+v, %v)", conf, err)
		}
		ch, err := svc.IssueChallenge(context.Background(), conf.KeyID)
		if err != nil {
			t.Fatalf("IssueChallenge: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/deploy?env=prod", bytes.NewReader([]byte(`{"ok":true}`)))
		if err := svc.Protocol().SignHTTPRequest(req, conf.KeyID, ch.Challenge, priv); err != nil {
			t.Fatalf("SignHTTPRequest: %v", err)
		}
		if _, res, err := svc.VerifyHTTPRequest(context.Background(), req); err != nil || res.Principal.ID != "alice" {
			t.Fatalf("VerifyHTTPRequest: (%+v, %v)", res, err)
		}
		if _, _, err := svc.VerifyHTTPRequest(context.Background(), req); !errors.Is(err, pubkeyauth.ErrReplayDetected) {
			t.Fatalf("replayed signed request = %v, want ErrReplayDetected", err)
		}
		if err := svc.RevokeKey(aliceCtx, authz, conf.KeyID); err != nil || revoked.Load() != 1 {
			t.Fatalf("RevokeKey: err=%v revoked=%d", err, revoked.Load())
		}
	})
}
