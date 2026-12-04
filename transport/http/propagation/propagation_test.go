package propagation_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

type staticVerifier struct{ res identity.Result }

func (staticVerifier) Kind() string { return identity.BearerKind }

func (v staticVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return v.res, nil
}

func makeImpersonatedCtx(t *testing.T) context.Context {
	t.Helper()
	pipe, err := identity.NewPipeline(staticVerifier{
		res: identity.Result{
			Status:    identity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "admin-1"},
			Tenant:    "t1",
			Method:    identity.MethodJWT,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	imp := &identity.Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	ctx, err = imp.Impersonate(ctx, identity.ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "user-42"},
		Tenant: "t1",
		Reason: "support",
	})
	if err != nil {
		t.Fatal(err)
	}
	resolver := scope.NewTenantResolver(identity.Identity)
	ctx, err = resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := i18n.ParseLocation("Asia/Taipei")
	ctx = i18n.WithLocale(ctx, "zh-Hant")
	ctx = i18n.WithTimezone(ctx, loc)
	ctx = observability.Restore(ctx, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ctx = observability.WithOperation(ctx, "op-123")
	return ctx
}

type handlerTransport struct {
	h http.Handler
}

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rr := httptest.NewRecorder()
	t.h.ServeHTTP(rr, r)
	return rr.Result(), nil
}

func TestPropagationHS256AndEdDSARoundTripAndSecurity(t *testing.T) {
	if _, err := propagation.NewSigner(nil, "svc"); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := propagation.Middleware(propagation.MiddlewareConfig{}); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatal(err)
	}

	for _, alg := range []keyring.Algorithm{keyring.AlgHS256, keyring.AlgEd25519} {
		t.Run(string(alg), func(t *testing.T) {
			ms, _ := keyring.NewMemoryStore()
			ring, _ := keyring.NewManager(ms)
			if _, err := ring.EnsureActive(context.Background(), propagation.PurposePropagation, alg); err != nil {
				t.Fatal(err)
			}

			now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
			curNow := now

			callerSigner, err := propagation.NewSigner(ring, "orders-api",
				propagation.WithPurpose(propagation.PurposePropagation),
				propagation.WithTTL(60*time.Second),
				propagation.WithClockSkew(5*time.Second),
				propagation.WithClock(func() time.Time { return curNow }),
			)
			if err != nil {
				t.Fatal(err)
			}
			downstreamSigner, err := propagation.NewSigner(ring, "billing-api",
				propagation.WithAllowedCallers("orders-api"),
				propagation.WithClockSkew(5*time.Second),
				propagation.WithClock(func() time.Time { return curNow }),
			)
			if err != nil {
				t.Fatal(err)
			}

			var authErr error
			mw, err := propagation.Middleware(propagation.MiddlewareConfig{
				Signer:        downstreamSigner,
				ScopeResolver: scope.NewTenantResolver(identity.Identity),
				RequireHeader: true,
				Validate: func(_ context.Context, _ propagation.Claims) error {
					return authErr
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			var capturedCtx context.Context
			handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capturedCtx = r.Context()
				w.WriteHeader(http.StatusOK)
			}))
			baseRT := handlerTransport{h: handler}

			// 1. Happy path via outbound RoundTripper preserves Principal, Actor (Impersonation), Scope, Locale, Timezone, OperationID!
			client := &http.Client{
				Transport: &propagation.RoundTripper{
					Base:   baseRT,
					Signer: callerSigner,
				},
			}
			req, _ := http.NewRequestWithContext(makeImpersonatedCtx(t), http.MethodGet, "http://billing.internal/charge", nil)
			resp, err := client.Do(req)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("downstream call: %v %+v", err, resp)
			}
			_ = resp.Body.Close()

			p, tid, ok := identity.Identity(capturedCtx)
			actor, isImp := identity.Actor(capturedCtx)
			sb, hasScope := scope.Current(capturedCtx)
			loc, _ := i18n.LocaleFromContext(capturedCtx)
			tz := i18n.TimezoneFromContext(capturedCtx)
			if !ok || p.ID != "user-42" || tid != "t1" || !isImp || actor.ID != "admin-1" ||
				!hasScope || sb.Ref.TenantID != "t1" || loc != "zh-Hant" || tz.String() != "Asia/Taipei" ||
				observability.OperationID(capturedCtx) != "op-123" {
				t.Fatalf("restored context mismatch: p=%+v tid=%s actor=%+v scope=%+v loc=%s tz=%s op=%s",
					p, tid, actor, sb, loc, tz, observability.OperationID(capturedCtx))
			}

			// 2. Missing header rejected with 401.
			rawClient := &http.Client{Transport: baseRT}
			resp2, err := rawClient.Get("http://billing.internal/charge")
			if err != nil || resp2.StatusCode != http.StatusUnauthorized {
				t.Fatalf("missing header expected 401, got %v %d", err, resp2.StatusCode)
			}
			_ = resp2.Body.Close()

			// 3. Tampered token rejected with 401.
			reqBad, _ := http.NewRequest(http.MethodGet, "http://billing.internal/charge", nil)
			reqBad.Header.Set(propagation.HeaderContext, "a.b.c")
			respBad, _ := rawClient.Do(reqBad)
			if respBad.StatusCode != http.StatusUnauthorized {
				t.Fatalf("tampered token expected 401, got %d", respBad.StatusCode)
			}
			_ = respBad.Body.Close()

			// 4. Expired token rejected with 401.
			tok, err := callerSigner.SignFromContext(makeImpersonatedCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			curNow = now.Add(2 * time.Minute)
			if _, err := downstreamSigner.Verify(context.Background(), tok); !errors.Is(err, propagation.ErrExpiredToken) {
				t.Fatalf("expected ErrExpiredToken, got %v", err)
			}
			curNow = now

			// 5. Untrusted caller service rejected with 403!
			rogueSigner, _ := propagation.NewSigner(ring, "rogue-svc", propagation.WithClock(func() time.Time { return curNow }))
			rogueTok, _ := rogueSigner.SignFromContext(makeImpersonatedCtx(t))
			reqRogue, _ := http.NewRequest(http.MethodGet, "http://billing.internal/charge", nil)
			reqRogue.Header.Set(propagation.HeaderContext, rogueTok)
			respRogue, _ := rawClient.Do(reqRogue)
			if respRogue.StatusCode != http.StatusForbidden {
				t.Fatalf("rogue caller expected 403, got %d", respRogue.StatusCode)
			}
			_ = respRogue.Body.Close()

			// 6. Authority validation failure rejected with 403!
			authErr = errors.New("tenant suspended")
			reqAuth, _ := http.NewRequestWithContext(makeImpersonatedCtx(t), http.MethodGet, "http://billing.internal/charge", nil)
			respAuth, _ := client.Do(reqAuth)
			if respAuth.StatusCode != http.StatusForbidden {
				t.Fatalf("authority failure expected 403, got %d", respAuth.StatusCode)
			}
			_ = respAuth.Body.Close()
			authErr = nil
		})
	}

	// Optional header pass-through when RequireHeader=false + RoundTripper nil guard + unsupported key alg.
	msAES, _ := keyring.NewMemoryStore()
	ringAES, _ := keyring.NewManager(msAES)
	_, _ = ringAES.EnsureActive(context.Background(), propagation.PurposePropagation, keyring.AlgAES256GCM)
	badSigner, _ := propagation.NewSigner(ringAES, "s")
	if _, err := badSigner.SignFromContext(makeImpersonatedCtx(t)); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for AES key, got %v", err)
	}
	if _, err := badSigner.SignFromContext(context.Background()); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatal(err)
	}
	if _, err := (&propagation.RoundTripper{}).RoundTrip(httptest.NewRequest("GET", "http://example.com", nil)); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatal(err)
	}
	mwOpt, _ := propagation.Middleware(propagation.MiddlewareConfig{
		Signer:        badSigner,
		ScopeResolver: scope.NewTenantResolver(identity.Identity),
		RequireHeader: false,
	})
	rr := httptest.NewRecorder()
	mwOpt(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })).
		ServeHTTP(rr, httptest.NewRequest("GET", "/open", nil))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("optional header expected 202, got %d", rr.Code)
	}

	// Additional Verify / SignFromContext error branches.
	ms3, _ := keyring.NewMemoryStore()
	ring3, _ := keyring.NewManager(ms3)
	_, _ = ring3.EnsureActive(context.Background(), propagation.PurposePropagation, keyring.AlgHS256)
	s3, _ := propagation.NewSigner(ring3, "svc3")
	if _, err := s3.SignFromContext(nil); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := s3.Verify(nil, "a.b.c"); !errors.Is(err, propagation.ErrInvalidConfig) {
		t.Fatal(err)
	}
	for _, badTok := range []string{
		"only-one-part",
		"!!!.b.c",
		"e30.!!!.c",
		"e30.e30.!!!",
		"e30.e30.e30", // missing kid
	} {
		if _, err := s3.Verify(context.Background(), badTok); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("badTok %q expected ErrInvalidToken, got %v", badTok, err)
		}
	}
	// Scope-only context (without identity) signs cleanly; tampered signature fails verification.
	scopeOnlyCtx, _ := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}).Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	tokValid, err := s3.SignFromContext(scopeOnlyCtx)
	if err != nil {
		t.Fatal(err)
	}
	tampered := tokValid[:len(tokValid)-2] + "AA"
	if _, err := s3.Verify(context.Background(), tampered); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatalf("tampered HS256 expected ErrInvalidToken, got %v", err)
	}
	// Invalid claims (empty tenant/principal).
	badClaimsTok, err := s3.Sign(context.Background(), propagation.Claims{
		CallerService: "svc3",
		IssuedAt:      time.Now().Unix(),
		ExpiresAt:     time.Now().Add(time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s3.Verify(context.Background(), badClaimsTok); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatalf("empty claims expected ErrInvalidToken, got %v", err)
	}
	// Tampered EdDSA signature.
	msEd, _ := keyring.NewMemoryStore()
	ringEd, _ := keyring.NewManager(msEd)
	_, _ = ringEd.EnsureActive(context.Background(), propagation.PurposePropagation, keyring.AlgEd25519)
	sEd, _ := propagation.NewSigner(ringEd, "svc-ed")
	tokEd, _ := sEd.SignFromContext(scopeOnlyCtx)
	if _, err := sEd.Verify(context.Background(), tokEd[:len(tokEd)-2]+"AA"); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatalf("tampered EdDSA expected ErrInvalidToken, got %v", err)
	}
	// Identity-only context (without scope) derives tenant scope.
	pipeID, _ := identity.NewPipeline(staticVerifier{res: identity.Result{
		Status: identity.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: "user", ID: "u9"}, Tenant: "t9", Method: identity.MethodJWT,
	}})
	idOnlyCtx, _ := pipeID.Authenticate(context.Background(), "tok")
	if _, err := s3.SignFromContext(idOnlyCtx); err != nil {
		t.Fatal(err)
	}
	// Missing kid & alg mismatch & ScopeResolver.Bind failure (403).
	if _, err := s3.Verify(context.Background(), "eyJhbGciOiJIUzI1NiIsImtpZCI6Im1pc3NpbmcifQ.e30.e30"); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatal(err)
	}
	kActive, _ := ring3.Active(context.Background(), propagation.PurposePropagation)
	hdrWrongAlg := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","kid":"` + kActive.ID + `"}`))
	if _, err := s3.Verify(context.Background(), hdrWrongAlg+".e30.e30"); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatal(err)
	}
	if _, err := sEd.Verify(context.Background(), tokValid); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatal(err)
	}
	mwBindFail, _ := propagation.Middleware(propagation.MiddlewareConfig{
		Signer:        s3,
		ScopeResolver: failingResolver{},
		RequireHeader: true,
	})
	rrBind := httptest.NewRecorder()
	reqBind := httptest.NewRequest("GET", "/x", nil)
	reqBind.Header.Set(propagation.HeaderContext, tokValid)
	mwBindFail(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })).ServeHTTP(rrBind, reqBind)
	if rrBind.Code != http.StatusForbidden {
		t.Fatalf("bind failure expected 403, got %d", rrBind.Code)
	}
}

type failingResolver struct{}

func (failingResolver) Bind(context.Context, scope.ScopeRef) (context.Context, error) {
	return nil, scope.ErrDenied
}
func (failingResolver) Current(context.Context) (scope.ScopeBinding, bool) {
	return scope.ScopeBinding{}, false
}
