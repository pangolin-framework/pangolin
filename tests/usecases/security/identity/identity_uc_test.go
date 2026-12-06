package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

type stubVerifier struct {
	kind  string
	calls *atomic.Int64
	fn    func(context.Context, identity.Credential) (identity.Result, error)
}

func (v stubVerifier) Kind() string { return v.kind }
func (v stubVerifier) Verify(ctx context.Context, c identity.Credential) (identity.Result, error) {
	if v.calls != nil {
		v.calls.Add(1)
	}
	return v.fn(ctx, c)
}

func TestUC_IDN_01_PipelineMultiVerifierAndAmbiguousCredential(t *testing.T) {
	var bearerCalls, apiKeyCalls atomic.Int64
	p, err := identity.NewPipeline(
		stubVerifier{
			kind:  "bearer",
			calls: &bearerCalls,
			fn: func(_ context.Context, c identity.Credential) (identity.Result, error) {
				if c.Value != "tok-alice" {
					return identity.Result{}, identity.ErrUnauthenticated
				}
				return identity.Result{
					Status:    identity.StatusAuthenticated,
					Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
					Tenant:    "t-alpha",
					Method:    identity.MethodJWT,
				}, nil
			},
		},
		stubVerifier{
			kind:  "apikey",
			calls: &apiKeyCalls,
			fn: func(_ context.Context, c identity.Credential) (identity.Result, error) {
				if c.Value != "ak-ci" {
					return identity.Result{}, identity.ErrUnauthenticated
				}
				return identity.Result{
					Status:    identity.StatusAuthenticated,
					Principal: scope.PrincipalRef{ID: "ci-bot", Kind: identity.PrincipalService},
					Tenant:    "t-beta",
					Method:    "apikey",
				}, nil
			},
		},
	)
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	t.Run("happy-matches-verifier-by-kind-without-fallback", func(t *testing.T) {
		bearerCalls.Store(0)
		apiKeyCalls.Store(0)

		ctxB, err := p.AuthenticateCredential(context.Background(), identity.Credential{Kind: "bearer", Value: "tok-alice"})
		if err != nil {
			t.Fatalf("Authenticate bearer: %v", err)
		}
		prin, ten, ok := identity.Identity(ctxB)
		if !ok || prin.ID != "alice" || ten != "t-alpha" || bearerCalls.Load() != 1 || apiKeyCalls.Load() != 0 {
			t.Fatalf("bearer result: ok=%v prin=%+v ten=%q calls=(%d,%d)", ok, prin, ten, bearerCalls.Load(), apiKeyCalls.Load())
		}

		ctxAK, err := p.AuthenticateCredential(context.Background(), identity.Credential{Kind: "apikey", Value: "ak-ci"})
		if err != nil {
			t.Fatalf("Authenticate apikey: %v", err)
		}
		prin2, ten2, ok2 := identity.Identity(ctxAK)
		if !ok2 || prin2.ID != "ci-bot" || ten2 != "t-beta" || apiKeyCalls.Load() != 1 {
			t.Fatalf("apikey result: ok=%v prin=%+v ten=%q", ok2, prin2, ten2)
		}
	})

	t.Run("negative-two-credentials-simultaneously-returns-AMBIGUOUS", func(t *testing.T) {
		extract := phttp.OneCredential(phttp.BearerCredentials(), phttp.CookieCredentials("sid"))
		req := httptest.NewRequest(http.MethodGet, "/v1/items", nil)
		req.Header.Set("Authorization", "Bearer tok-alice")
		req.AddCookie(&http.Cookie{Name: "sid", Value: "sess-123"})

		_, hasCred, err := extract(req)
		if !errors.Is(err, phttp.ErrAmbiguousCredential) || hasCred {
			t.Fatalf("OneCredential(both) = (has=%v, err=%v), want ErrAmbiguousCredential", hasCred, err)
		}
	})

	t.Run("boundary-duplicate-verifier-kind-rejected-at-construction", func(t *testing.T) {
		if _, err := identity.NewPipeline(
			stubVerifier{kind: "bearer"},
			stubVerifier{kind: "bearer"},
		); err == nil {
			t.Fatal("expected NewPipeline to reject duplicate verifier kind")
		}
		if _, err := p.AuthenticateCredential(context.Background(), identity.Credential{Kind: "unknown", Value: "x"}); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("unknown kind err = %v, want ErrUnauthenticated", err)
		}
	})
}

func TestUC_IDN_02_MaxCredentialBytesEnforced(t *testing.T) {
	var verifierCalled atomic.Int64
	p, err := identity.NewPipeline(stubVerifier{
		kind:  "bearer",
		calls: &verifierCalled,
		fn: func(context.Context, identity.Credential) (identity.Result, error) {
			return identity.Result{
				Status:    identity.StatusAuthenticated,
				Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
				Tenant:    "t-alpha",
				Method:    identity.MethodJWT,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	t.Run("negative-oversized-credential-rejected-before-verifier", func(t *testing.T) {
		verifierCalled.Store(0)
		oversized := strings.Repeat("a", identity.MaxCredentialBytes+1)
		ctx, err := p.Authenticate(context.Background(), oversized)
		if !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("oversized err = %v, want ErrUnauthenticated", err)
		}
		if verifierCalled.Load() != 0 {
			t.Fatalf("verifier called %d times on oversized credential, want 0", verifierCalled.Load())
		}
		if _, _, ok := identity.Identity(ctx); ok {
			t.Fatal("identity must not be installed on rejected credential")
		}
	})

	t.Run("boundary-exact-MaxCredentialBytes-accepted", func(t *testing.T) {
		verifierCalled.Store(0)
		exact := strings.Repeat("a", identity.MaxCredentialBytes)
		ctx, err := p.Authenticate(context.Background(), exact)
		if err != nil {
			t.Fatalf("exact MaxCredentialBytes err = %v", err)
		}
		if verifierCalled.Load() != 1 {
			t.Fatalf("verifierCalled = %d, want 1", verifierCalled.Load())
		}
		if prin, _, ok := identity.Identity(ctx); !ok || prin.ID != "alice" {
			t.Fatalf("identity = (%+v, %v)", prin, ok)
		}
	})

	t.Run("happy-normal-credential-passes", func(t *testing.T) {
		ctx, err := p.Authenticate(context.Background(), "normal-token")
		if err != nil {
			t.Fatalf("normal token err = %v", err)
		}
		if _, _, ok := identity.Identity(ctx); !ok {
			t.Fatal("expected identity installed")
		}
	})
}

func TestUC_IDN_04_ImpersonationAuditAndDetachesUOW(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "idn_04")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	adminCtx := actors.AsUser(t, "t-alpha", "admin-alice")

	var auditedActor, auditedTarget scope.PrincipalRef
	var auditedReason string
	var auditCount atomic.Int64

	imp := &identity.Impersonator{
		Authorize: func(_ context.Context, actor, target scope.PrincipalRef, tenant string) error {
			if actor.ID == "admin-alice" && tenant == "t-alpha" {
				return nil
			}
			return identity.ErrImpersonationDenied
		},
		Audit: func(_ context.Context, actor, target scope.PrincipalRef, _, reason string) error {
			auditCount.Add(1)
			auditedActor = actor
			auditedTarget = target
			auditedReason = reason
			return nil
		},
	}

	t.Run("happy-authorized-impersonation-sets-identity-actor-and-detaches-uow", func(t *testing.T) {
		auditCount.Store(0)
		err := mgr.Within(adminCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			if _, ok := uow.Current(work); !ok {
				return errors.New("expected active UOW before impersonate")
			}
			impCtx, err := imp.Impersonate(work, identity.ImpersonationRequest{
				Target: scope.PrincipalRef{ID: "bob", Kind: identity.PrincipalUser},
				Tenant: "t-alpha",
				Reason: "support-ticket-123",
			})
			if err != nil {
				return err
			}
			// Must detach active UOW and clear prior scope binding.
			if _, ok := uow.Current(impCtx); ok {
				return errors.New("Impersonate must detach active UOW")
			}
			if _, ok := scope.Current(impCtx); ok {
				return errors.New("Impersonate must clear prior scope binding")
			}
			subj, ten, ok := identity.Identity(impCtx)
			if !ok || subj.ID != "bob" || ten != "t-alpha" {
				return errors.New("wrong impersonated subject")
			}
			actor, actorOK := identity.Actor(impCtx)
			if !actorOK || actor.ID != "admin-alice" {
				return errors.New("wrong Actor")
			}
			if !identity.IsImpersonating(impCtx) {
				return errors.New("IsImpersonating must be true")
			}
			// Original work context remains intact.
			if _, ok := uow.Current(work); !ok {
				return errors.New("Impersonate mutated parent work context")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Impersonate inside UOW: %v", err)
		}
		if auditCount.Load() != 1 || auditedActor.ID != "admin-alice" || auditedTarget.ID != "bob" || auditedReason != "support-ticket-123" {
			t.Fatalf("audit = (cnt=%d actor=%+v target=%+v reason=%q)", auditCount.Load(), auditedActor, auditedTarget, auditedReason)
		}
	})

	t.Run("negative-unauthorized-actor-denied-and-not-installed", func(t *testing.T) {
		unprivCtx := actors.AsUser(t, "t-alpha", "regular-eve")
		auditCount.Store(0)
		_, err := imp.Impersonate(unprivCtx, identity.ImpersonationRequest{
			Target: scope.PrincipalRef{ID: "bob", Kind: identity.PrincipalUser},
			Tenant: "t-alpha",
			Reason: "abuse",
		})
		if !errors.Is(err, identity.ErrImpersonationDenied) {
			t.Fatalf("err = %v, want ErrImpersonationDenied", err)
		}
		if auditCount.Load() != 0 {
			t.Fatalf("audit ran %d times on unauthorized attempt", auditCount.Load())
		}
	})

	t.Run("boundary-chained-impersonation-and-self-impersonation-rejected", func(t *testing.T) {
		// Self-impersonation rejected.
		if _, err := imp.Impersonate(adminCtx, identity.ImpersonationRequest{
			Target: scope.PrincipalRef{ID: "admin-alice", Kind: identity.PrincipalUser},
			Tenant: "t-alpha",
			Reason: "self",
		}); err == nil {
			t.Fatal("expected self-impersonation to be rejected")
		}

		// Chained impersonation rejected.
		impCtx, err := imp.Impersonate(adminCtx, identity.ImpersonationRequest{
			Target: scope.PrincipalRef{ID: "bob", Kind: identity.PrincipalUser},
			Tenant: "t-alpha",
			Reason: "first-hop",
		})
		if err != nil {
			t.Fatalf("first hop: %v", err)
		}
		if _, err := imp.Impersonate(impCtx, identity.ImpersonationRequest{
			Target: scope.PrincipalRef{ID: "charlie", Kind: identity.PrincipalUser},
			Tenant: "t-alpha",
			Reason: "second-hop",
		}); err == nil {
			t.Fatal("expected chained impersonation to be rejected")
		}
		_ = sequence.NewStore(env.Dialect)
	})
}

func TestUC_IDN_03_MFAChallengeAndPendingStatusPropagatedWithoutIdentity(t *testing.T) {
	v := stubVerifier{
		kind: "bearer",
		fn: func(_ context.Context, c identity.Credential) (identity.Result, error) {
			switch c.Value {
			case "needs-mfa":
				return identity.Result{
					Status:    identity.StatusChallenge,
					Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
					Tenant:    "t-alpha",
					Challenge: &identity.Challenge{
						ID:      "chal-1",
						Reason:  "totp-required",
						Methods: []string{"totp", "webauthn"},
					},
				}, nil
			case "push-pending":
				return identity.Result{
					Status:    identity.StatusPending,
					Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
					Tenant:    "t-alpha",
					Challenge: &identity.Challenge{
						ID:      "pend-1",
						Reason:  "approve-on-device",
						Methods: []string{"push"},
					},
				}, nil
			case "mfa-ok":
				return identity.Result{
					Status:     identity.StatusAuthenticated,
					Principal:  scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
					Tenant:     "t-alpha",
					Method:     "password+totp",
					Assurances: []string{"mfa", "phishing-resistant"},
				}, nil
			default:
				return identity.Result{}, identity.ErrUnauthenticated
			}
		},
	}
	p, err := identity.NewPipeline(v)
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	t.Run("negative-challenge-propagates-ChallengeError-and-installs-no-identity", func(t *testing.T) {
		outCtx, err := p.Authenticate(context.Background(), "needs-mfa")
		var ce *identity.ChallengeError
		if !errors.As(err, &ce) {
			t.Fatalf("err = %v, want *identity.ChallengeError", err)
		}
		if ce.Challenge.ID != "chal-1" || ce.Challenge.Reason != "totp-required" || len(ce.Challenge.Methods) != 2 {
			t.Fatalf("Challenge = %+v", ce.Challenge)
		}
		if _, _, ok := identity.Identity(outCtx); ok {
			t.Fatal("Challenge status must not install usable identity")
		}
	})

	t.Run("negative-pending-propagates-PendingError-and-installs-no-identity", func(t *testing.T) {
		outCtx, err := p.Authenticate(context.Background(), "push-pending")
		var pe *identity.PendingError
		if !errors.As(err, &pe) {
			t.Fatalf("err = %v, want *identity.PendingError", err)
		}
		if pe.Challenge.ID != "pend-1" || pe.Challenge.Reason != "approve-on-device" {
			t.Fatalf("Pending Challenge = %+v", pe.Challenge)
		}
		if _, _, ok := identity.Identity(outCtx); ok {
			t.Fatal("Pending status must not install usable identity")
		}
	})

	t.Run("happy-completed-stepup-installs-identity-with-mfa-assurances", func(t *testing.T) {
		outCtx, err := p.Authenticate(context.Background(), "mfa-ok")
		if err != nil {
			t.Fatalf("mfa-ok err = %v", err)
		}
		prin, ten, ok := identity.Identity(outCtx)
		if !ok || prin.ID != "alice" || ten != "t-alpha" {
			t.Fatalf("Identity = (%+v, %q, %v)", prin, ten, ok)
		}
		method, assurances, mOK := identity.Method(outCtx)
		if !mOK || method != "password+totp" || len(assurances) != 2 {
			t.Fatalf("Method = (%q, %v, %v)", method, assurances, mOK)
		}
	})
}
