package propagation_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newPropKeyRing(t *testing.T) keyring.KeyRing {
	t.Helper()
	k, err := keyring.GenerateKey(keyring.PurposeRequestSigning, keyring.AlgHS256, time.Now().UTC())
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	st, err := keyring.NewMemoryStore(k)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	mgr, err := keyring.NewManager(st)
	if err != nil {
		t.Fatalf("keyring.NewManager: %v", err)
	}
	return mgr
}

func TestUC_PROP_01_ServiceASignsServiceBVerifiesAndRestoresContext(t *testing.T) {
	ring := newPropKeyRing(t)
	clk := ucharness.NewDefaultClock()
	actors := ucharness.NewActors(t, nil)
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)

	signerA, err := propagation.NewSigner(ring, "service-a", propagation.WithClock(clk.Now), propagation.WithTTL(time.Minute))
	if err != nil {
		t.Fatalf("NewSigner A: %v", err)
	}
	verifierB, err := propagation.NewSigner(ring, "service-b", propagation.WithClock(clk.Now), propagation.WithAllowedCallers("service-a"))
	if err != nil {
		t.Fatalf("NewSigner B: %v", err)
	}

	serviceBResolver := scope.NewTenantResolver(identity.Identity)

	mw, err := propagation.Middleware(propagation.MiddlewareConfig{
		Signer:        verifierB,
		ScopeResolver: serviceBResolver,
	})
	if err != nil {
		t.Fatalf("Middleware: %v", err)
	}

	var gotTenant string
	var gotPrincipal scope.PrincipalRef
	var gotIdentityPrincipal scope.PrincipalRef
	var gotIdentityTenant string
	var gotLocale string
	var gotTZ string
	var gotTP string
	downstream := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := scope.Current(r.Context()); ok {
			gotTenant = b.Ref.TenantID
			gotPrincipal = b.Principal
		}
		if p, tid, ok := identity.Identity(r.Context()); ok {
			gotIdentityPrincipal = p
			gotIdentityTenant = tid
		}
		gotLocale, _ = i18n.LocaleFromContext(r.Context())
		if tz := i18n.TimezoneFromContext(r.Context()); tz != nil {
			gotTZ = tz.String()
		}
		gotTP = observability.TraceParent(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("happy-roundtripper-signs-and-middleware-restores-tenant-principal-locale-tz-trace", func(t *testing.T) {
		ctx := actors.AsUser(t, "t-alpha", "alice")
		ctx = i18n.WithLocale(ctx, "zh-Hant")
		loc, _ := i18n.ParseLocation("Asia/Taipei")
		ctx = i18n.WithTimezone(ctx, loc)
		ctx = observability.Restore(ctx, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")

		rt := &propagation.RoundTripper{
			Signer: signerA,
			Base: rtFunc(func(req *http.Request) (*http.Response, error) {
				// Simulate fresh HTTP wire hop on Service B with clean context.Background().
				wireReq := req.Clone(context.Background())
				rec := httptest.NewRecorder()
				downstream.ServeHTTP(rec, wireReq)
				return rec.Result(), nil
			}),
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://service-b/internal", nil)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
		if gotTenant != "t-alpha" || gotPrincipal.ID != "alice" || gotIdentityTenant != "t-alpha" || gotIdentityPrincipal.ID != "alice" {
			t.Fatalf("restored identity mismatch: tenant=%q principal=%+v id=(%q,%+v)", gotTenant, gotPrincipal, gotIdentityTenant, gotIdentityPrincipal)
		}
		if gotLocale != "zh-Hant" || gotTZ != "Asia/Taipei" || gotTP == "" {
			t.Fatalf("restored ambient mismatch: loc=%q tz=%q tp=%q", gotLocale, gotTZ, gotTP)
		}
	})

	t.Run("negative-unsigned-request-fails-closed-with-401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://service-b/internal", nil)
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		downstream.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned status=%d, want 401", rec.Code)
		}
	})

	t.Run("boundary-allow-missing-header-passes-through-without-installing-binding", func(t *testing.T) {
		optMW, err := propagation.Middleware(propagation.MiddlewareConfig{
			Signer:             verifierB,
			ScopeResolver:      actors.Registry,
			AllowMissingHeader: true,
		})
		if err != nil {
			t.Fatalf("Middleware AllowMissingHeader: %v", err)
		}
		var hasScope bool
		h := optMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, hasScope = scope.Current(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/open", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || hasScope {
			t.Fatalf("status=%d hasScope=%v, want 200 and false", rec.Code, hasScope)
		}
	})
}

func TestUC_PROP_02_ExpiredSkewTamperedCallerAndPurposeRejected(t *testing.T) {
	ring := newPropKeyRing(t)
	clk := ucharness.NewDefaultClock()
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	signerA, _ := propagation.NewSigner(ring, "service-a", propagation.WithClock(clk.Now), propagation.WithTTL(30*time.Second))
	verifierB, _ := propagation.NewSigner(ring, "service-b",
		propagation.WithClock(clk.Now),
		propagation.WithClockSkew(5*time.Second),
		propagation.WithAllowedCallers("service-a"),
	)

	tok, err := signerA.SignFromContext(ctx)
	if err != nil {
		t.Fatalf("SignFromContext: %v", err)
	}

	serviceBResolver := scope.NewTenantResolver(identity.Identity)
	mw, _ := propagation.Middleware(propagation.MiddlewareConfig{
		Signer:        verifierB,
		ScopeResolver: serviceBResolver,
	})
	var nextCalls int
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusOK)
	}))

	sendTok := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/work", nil)
		req.Header.Set(propagation.HeaderContext, token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	t.Run("happy-within-ttl-and-allowed-caller-passes", func(t *testing.T) {
		if code := sendTok(tok); code != http.StatusOK {
			t.Fatalf("code=%d, want 200", code)
		}
	})

	t.Run("negative-expired-past-skew-and-tampered-token-rejected", func(t *testing.T) {
		// 1. Tamper signature byte deterministically (avoiding trailing base64 padding bits).
		parts := strings.Split(tok, ".")
		sig, decErr := base64.RawURLEncoding.DecodeString(parts[2])
		if decErr != nil || len(sig) == 0 {
			t.Fatalf("decode signature: %v", decErr)
		}
		sig[0] ^= 0xFF
		parts[2] = base64.RawURLEncoding.EncodeToString(sig)
		tampered := strings.Join(parts, ".")
		if code := sendTok(tampered); code != http.StatusUnauthorized {
			t.Fatalf("tampered code=%d, want 401", code)
		}

		// 2. Advance past TTL (30s) + clock skew (5s) -> expired.
		clk.Advance(40 * time.Second)
		if code := sendTok(tok); code != http.StatusUnauthorized {
			t.Fatalf("expired code=%d, want 401", code)
		}
	})

	t.Run("boundary-untrusted-caller-and-different-purpose-rejected", func(t *testing.T) {
		// Untrusted caller "service-evil" -> 403 ErrUntrustedCaller.
		evilSigner, _ := propagation.NewSigner(ring, "service-evil", propagation.WithClock(clk.Now))
		evilTok, _ := evilSigner.SignFromContext(ctx)
		if code := sendTok(evilTok); code != http.StatusForbidden {
			t.Fatalf("untrusted caller code=%d, want 403", code)
		}

		// Different purpose key -> rejected.
		otherKey, _ := keyring.GenerateKey("other.purpose", keyring.AlgHS256, clk.Now())
		otherSt, _ := keyring.NewMemoryStore(otherKey)
		otherRing, _ := keyring.NewManager(otherSt)
		otherPurposeSigner, _ := propagation.NewSigner(otherRing, "service-a", propagation.WithPurpose("other.purpose"), propagation.WithClock(clk.Now))
		otherTok, _ := otherPurposeSigner.SignFromContext(ctx)
		if code := sendTok(otherTok); code != http.StatusUnauthorized {
			t.Fatalf("wrong purpose code=%d, want 401", code)
		}

		// Within clock skew (TTL=30s, advance 32s <= 35s) -> still accepted!
		freshTok, _ := signerA.SignFromContext(ctx)
		clk.Advance(32 * time.Second)
		if code := sendTok(freshTok); code != http.StatusOK {
			t.Fatalf("within clock skew code=%d, want 200", code)
		}
		_ = nextCalls
	})
}
