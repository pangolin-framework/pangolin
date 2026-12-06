package propagation_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
		Signer:             badSigner,
		ScopeResolver:      scope.NewTenantResolver(identity.Identity),
		AllowMissingHeader: true,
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
	tamperSig := func(tok string) string {
		parts := strings.Split(tok, ".")
		sig, decErr := base64.RawURLEncoding.DecodeString(parts[2])
		if decErr != nil || len(sig) == 0 {
			t.Fatalf("decode signature: %v", decErr)
		}
		sig[0] ^= 0xFF
		parts[2] = base64.RawURLEncoding.EncodeToString(sig)
		return strings.Join(parts, ".")
	}
	tampered := tamperSig(tokValid)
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
	if _, err := sEd.Verify(context.Background(), tamperSig(tokEd)); !errors.Is(err, propagation.ErrInvalidToken) {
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

// --- Regression tests for v0.5.1 audit fixes (PROP-1..PROP-6) ---

type staticKeyRing struct {
	active   keyring.Key
	byID     map[string]keyring.Key
	getCalls atomic.Int32
}

func (r *staticKeyRing) Active(context.Context, string) (keyring.Key, error) { return r.active, nil }
func (r *staticKeyRing) EnsureActive(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return r.active, nil
}
func (r *staticKeyRing) Get(_ context.Context, _ string, id string) (keyring.Key, error) {
	r.getCalls.Add(1)
	k, ok := r.byID[id]
	if !ok {
		return keyring.Key{}, keyring.ErrKeyNotFound
	}
	return k, nil
}
func (r *staticKeyRing) List(context.Context, string) ([]keyring.KeyMetadata, error) { return nil, nil }
func (r *staticKeyRing) Rotate(context.Context, string, keyring.Algorithm) (keyring.Key, error) {
	return keyring.Key{}, nil
}
func (r *staticKeyRing) Revoke(context.Context, string, string) error { return nil }

func TestPropagationV051AuditRegressions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

	ms, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(ms)
	kHS, _ := ring.EnsureActive(ctx, propagation.PurposePropagation, keyring.AlgHS256)

	s, err := propagation.NewSigner(ring, "orders-api",
		propagation.WithTTL(60*time.Second),
		propagation.WithClockSkew(5*time.Second),
		propagation.WithClock(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("PROP-1_FailClosedByDefault", func(t *testing.T) {
		mw, err := propagation.Middleware(propagation.MiddlewareConfig{
			Signer:        s,
			ScopeResolver: scope.NewTenantResolver(identity.Identity),
		})
		if err != nil {
			t.Fatal(err)
		}
		rr := httptest.NewRecorder()
		called := false
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/orders", nil))
		if called || rr.Code != http.StatusUnauthorized {
			t.Fatalf("expected fail-closed 401 by default, called=%v code=%d", called, rr.Code)
		}
	})

	t.Run("PROP-2_DuplicateSmugglingBlankHeaderAndStripping", func(t *testing.T) {
		tok, err := s.SignFromContext(makeImpersonatedCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		mw, _ := propagation.Middleware(propagation.MiddlewareConfig{
			Signer:             s,
			ScopeResolver:      scope.NewTenantResolver(identity.Identity),
			AllowMissingHeader: true,
		})
		var seenHeader string
		var seenHeaderPresent bool
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenHeader = r.Header.Get(propagation.HeaderContext)
			_, seenHeaderPresent = r.Header[http.CanonicalHeaderKey(propagation.HeaderContext)]
			w.WriteHeader(http.StatusOK)
		}))

		// Duplicate header values rejected 401.
		reqDup := httptest.NewRequest(http.MethodGet, "/x", nil)
		reqDup.Header.Add(propagation.HeaderContext, tok)
		reqDup.Header.Add(propagation.HeaderContext, tok)
		rrDup := httptest.NewRecorder()
		h.ServeHTTP(rrDup, reqDup)
		if rrDup.Code != http.StatusUnauthorized {
			t.Fatalf("duplicate header expected 401, got %d", rrDup.Code)
		}

		// Single blank header rejected 401 even with AllowMissingHeader: true!
		reqBlank := httptest.NewRequest(http.MethodGet, "/x", nil)
		reqBlank.Header.Set(propagation.HeaderContext, "   ")
		rrBlank := httptest.NewRecorder()
		h.ServeHTTP(rrBlank, reqBlank)
		if rrBlank.Code != http.StatusUnauthorized {
			t.Fatalf("blank header expected 401, got %d", rrBlank.Code)
		}

		// Valid header MUST be stripped on cloned request before calling next, without mutating original request.
		reqOK := httptest.NewRequest(http.MethodGet, "/x", nil)
		reqOK.Header.Set(propagation.HeaderContext, tok)
		rrOK := httptest.NewRecorder()
		h.ServeHTTP(rrOK, reqOK)
		if rrOK.Code != http.StatusOK {
			t.Fatalf("valid header expected 200, got %d", rrOK.Code)
		}
		if seenHeader != "" || seenHeaderPresent {
			t.Fatalf("HeaderContext was not stripped before next handler: %q present=%v", seenHeader, seenHeaderPresent)
		}
		if reqOK.Header.Get(propagation.HeaderContext) != tok {
			t.Fatalf("original request header should not be mutated")
		}
	})

	t.Run("PROP-3_EmptyAllowlistRejected", func(t *testing.T) {
		if _, err := propagation.NewSigner(ring, "svc", propagation.WithAllowedCallers()); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("empty WithAllowedCallers expected ErrInvalidConfig, got %v", err)
		}
		if _, err := propagation.NewSigner(ring, "svc", propagation.WithAllowedCallers("", "   ")); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("blank WithAllowedCallers expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("PROP-4_ClaimsValidation", func(t *testing.T) {
		validScope := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		validPrincipal := scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"}
		badCases := []struct {
			name   string
			claims propagation.Claims
		}{
			{
				name: "empty-caller",
				claims: propagation.Claims{
					CallerService: "   ",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     validPrincipal,
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "zero-iat",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      0,
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     validPrincipal,
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "exp-lte-iat",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Unix(),
					Principal:     validPrincipal,
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "ttl-exceeds-configured-max",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(5 * time.Minute).Unix(),
					Principal:     validPrincipal,
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "invalid-principal-kind",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     scope.PrincipalRef{Kind: "superuser", ID: "u1"},
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "actor-empty-id",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     validPrincipal,
					Actor:         &scope.PrincipalRef{Kind: identity.PrincipalUser, ID: ""},
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "actor-invalid-kind",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     validPrincipal,
					Actor:         &scope.PrincipalRef{Kind: "root", ID: "a1"},
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
			{
				name: "actor-equals-principal",
				claims: propagation.Claims{
					CallerService: "orders-api",
					IssuedAt:      now.Unix(),
					ExpiresAt:     now.Add(30 * time.Second).Unix(),
					Principal:     validPrincipal,
					Actor:         &scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"},
					TenantID:      "t1",
					Scope:         validScope,
				},
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				tok, err := s.Sign(ctx, tc.claims)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Verify(ctx, tok); !errors.Is(err, propagation.ErrInvalidToken) {
					t.Fatalf("%s: expected ErrInvalidToken, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("PROP-5_KeyLifecycleShortHS256AndEd25519PublicKey", func(t *testing.T) {
		validClaims := propagation.Claims{
			CallerService: "orders-api",
			IssuedAt:      now.Unix(),
			ExpiresAt:     now.Add(30 * time.Second).Unix(),
			Principal:     scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"},
			TenantID:      "t1",
			Scope:         scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		}

		// Revoked key rejected on Sign and Verify.
		revKey := kHS.Clone()
		revKey.State = keyring.StateRevoked
		revRing := &staticKeyRing{active: revKey, byID: map[string]keyring.Key{revKey.ID: revKey}}
		revSigner, _ := propagation.NewSigner(revRing, "orders-api", propagation.WithClock(func() time.Time { return now }))
		if _, err := revSigner.Sign(ctx, validClaims); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("revoked key Sign expected ErrInvalidConfig, got %v", err)
		}
		goodTok, _ := s.Sign(ctx, validClaims)
		if _, err := revSigner.Verify(ctx, goodTok); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("revoked key Verify expected ErrInvalidToken, got %v", err)
		}

		// Expired key rejected on Sign and Verify.
		expAt := now
		expKey := kHS.Clone()
		expKey.ExpiresAt = &expAt
		expRing := &staticKeyRing{active: expKey, byID: map[string]keyring.Key{expKey.ID: expKey}}
		expSigner, _ := propagation.NewSigner(expRing, "orders-api", propagation.WithClock(func() time.Time { return now }))
		if _, err := expSigner.Sign(ctx, validClaims); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("expired key Sign expected ErrInvalidConfig, got %v", err)
		}
		if _, err := expSigner.Verify(ctx, goodTok); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("expired key Verify expected ErrInvalidToken, got %v", err)
		}

		// Short HS256 key (<32 bytes) rejected on Sign and Verify.
		shortKey := keyring.Key{
			ID:        "k_short",
			Purpose:   propagation.PurposePropagation,
			Algorithm: keyring.AlgHS256,
			State:     keyring.StateActive,
			Material:  keyring.NewSecretBytes([]byte("too-short")),
		}
		shortRing := &staticKeyRing{active: shortKey, byID: map[string]keyring.Key{"k_short": shortKey}}
		shortSigner, _ := propagation.NewSigner(shortRing, "orders-api", propagation.WithClock(func() time.Time { return now }))
		if _, err := shortSigner.Sign(ctx, validClaims); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("short HS256 Sign expected ErrInvalidConfig, got %v", err)
		}
		hdrShort := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","kid":"k_short"}`))
		if _, err := shortSigner.Verify(ctx, hdrShort+".e30.e30"); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("short HS256 Verify expected ErrInvalidToken, got %v", err)
		}

		// Ed25519 verification accepts 32-byte public key material directly!
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		edPrivKey := keyring.Key{
			ID: "k_ed1", Purpose: propagation.PurposePropagation, Algorithm: keyring.AlgEd25519,
			State: keyring.StateActive, Material: keyring.NewSecretBytes(priv),
		}
		edPubKey := keyring.Key{
			ID: "k_ed1", Purpose: propagation.PurposePropagation, Algorithm: keyring.AlgEd25519,
			State: keyring.StateActive, Material: keyring.NewSecretBytes(pub),
		}
		edSignRing := &staticKeyRing{active: edPrivKey, byID: map[string]keyring.Key{"k_ed1": edPrivKey}}
		edPubRing := &staticKeyRing{active: edPubKey, byID: map[string]keyring.Key{"k_ed1": edPubKey}}
		edSigner, _ := propagation.NewSigner(edSignRing, "orders-api", propagation.WithClock(func() time.Time { return now }))
		edVerifier, _ := propagation.NewSigner(edPubRing, "billing-api", propagation.WithClock(func() time.Time { return now }))
		edTok, err := edSigner.Sign(ctx, validClaims)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := edVerifier.Verify(ctx, edTok); err != nil || got.Principal.ID != "u1" {
			t.Fatalf("32-byte Ed25519 public key verify failed: %+v %v", got, err)
		}
		// Wrong-length Ed25519 key fails closed.
		edBadKey := keyring.Key{
			ID: "k_ed1", Purpose: propagation.PurposePropagation, Algorithm: keyring.AlgEd25519,
			State: keyring.StateActive, Material: keyring.NewSecretBytes([]byte("bad-len")),
		}
		edBadSigner, _ := propagation.NewSigner(&staticKeyRing{active: edBadKey, byID: map[string]keyring.Key{"k_ed1": edBadKey}}, "svc", propagation.WithClock(func() time.Time { return now }))
		if _, err := edBadSigner.Sign(ctx, validClaims); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("bad len Ed25519 Sign expected ErrInvalidConfig, got %v", err)
		}
		if _, err := edBadSigner.Verify(ctx, edTok); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("bad len Ed25519 Verify expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("PROP-6_NilGuardsContextMismatchSingleVerifyAndSafeErrors", func(t *testing.T) {
		var nilSigner *propagation.Signer
		if _, err := nilSigner.Sign(ctx, propagation.Claims{}); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("nil receiver Sign expected ErrInvalidConfig, got %v", err)
		}
		if _, err := s.Sign(nil, propagation.Claims{}); !errors.Is(err, propagation.ErrInvalidConfig) {
			t.Fatalf("nil ctx Sign expected ErrInvalidConfig, got %v", err)
		}

		// Mismatched identity vs scope binding rejected by SignFromContext.
		pipeID, _ := identity.NewPipeline(staticVerifier{res: identity.Result{
			Status:    identity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"},
			Tenant:    "t1",
			Method:    identity.MethodJWT,
		}})
		idCtx, _ := pipeID.Authenticate(ctx, "tok")
		otherScopeRes := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "bob"}, "t2", true
		})
		mismatchedCtx, _ := otherScopeRes.Bind(idCtx, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
		if _, err := s.SignFromContext(mismatchedCtx); !errors.Is(err, propagation.ErrInvalidToken) {
			t.Fatalf("mismatched identity/scope expected ErrInvalidToken, got %v", err)
		}

		// Single verification per request (KeyRing.Get called exactly once!) & constant safe error messages.
		countRing := &staticKeyRing{active: kHS, byID: map[string]keyring.Key{kHS.ID: kHS}}
		singleSigner, _ := propagation.NewSigner(countRing, "billing-api",
			propagation.WithAllowedCallers("orders-api"),
			propagation.WithClock(func() time.Time { return now }),
		)
		mw, _ := propagation.Middleware(propagation.MiddlewareConfig{
			Signer:        singleSigner,
			ScopeResolver: scope.NewTenantResolver(identity.Identity),
		})
		tok, _ := s.SignFromContext(makeImpersonatedCtx(t))
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Header.Set(propagation.HeaderContext, tok)
		rr := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%q", rr.Code, rr.Body.String())
		}
		if countRing.getCalls.Load() != 1 {
			t.Fatalf("expected Verify/KeyRing.Get called exactly ONCE, got %d", countRing.getCalls.Load())
		}

		// Safe constant error text (no secret/caller name leakage in 403/401 body).
		rogueSigner, _ := propagation.NewSigner(countRing, "secret-internal-caller-xyz", propagation.WithClock(func() time.Time { return now }))
		rogueTok, _ := rogueSigner.SignFromContext(makeImpersonatedCtx(t))
		reqRogue := httptest.NewRequest(http.MethodGet, "/x", nil)
		reqRogue.Header.Set(propagation.HeaderContext, rogueTok)
		rrRogue := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rrRogue, reqRogue)
		if rrRogue.Code != http.StatusForbidden || strings.Contains(rrRogue.Body.String(), "secret-internal-caller-xyz") {
			t.Fatalf("unexpected 403 response or leaked caller name: code=%d body=%q", rrRogue.Code, rrRogue.Body.String())
		}
		// Expired token returns 401 with ErrExpiredToken constant body.
		pastSigner, _ := propagation.NewSigner(countRing, "orders-api", propagation.WithClock(func() time.Time { return now.Add(-5 * time.Minute) }))
		expTok, _ := pastSigner.SignFromContext(makeImpersonatedCtx(t))
		reqExp := httptest.NewRequest(http.MethodGet, "/x", nil)
		reqExp.Header.Set(propagation.HeaderContext, expTok)
		rrExp := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rrExp, reqExp)
		if rrExp.Code != http.StatusUnauthorized || strings.TrimSpace(rrExp.Body.String()) != propagation.ErrExpiredToken.Error() {
			t.Fatalf("expected 401 PROPAGATION_EXPIRED_TOKEN, got code=%d body=%q", rrExp.Code, rrExp.Body.String())
		}
	})
}
