package propagation_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func p1NewPropKeyRing(t *testing.T) keyring.KeyRing {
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

func TestUC_PROP_03_AuthorityValidatorRejectsRevokedIdentity(t *testing.T) {
	ring := p1NewPropKeyRing(t)
	clk := ucharness.NewDefaultClock()
	memAuth := ucharness.NewMemoryAuthority()
	actors := ucharness.NewActors(t, nil, ucharness.WithAuthority(memAuth))

	aliceRef := scope.PrincipalRef{ID: "alice", Kind: "user"}
	memAuth.Grant("t-alpha", aliceRef, "1")

	signerA, err := propagation.NewSigner(ring, "service-a", propagation.WithClock(clk.Now), propagation.WithTTL(time.Minute))
	if err != nil {
		t.Fatalf("NewSigner A: %v", err)
	}
	verifierB, err := propagation.NewSigner(ring, "service-b", propagation.WithClock(clk.Now), propagation.WithAllowedCallers("service-a"))
	if err != nil {
		t.Fatalf("NewSigner B: %v", err)
	}

	aliceCtx := actors.AsUser(t, "t-alpha", "alice")
	tok, err := signerA.SignFromContext(aliceCtx)
	if err != nil {
		t.Fatalf("SignFromContext: %v", err)
	}

	serviceBResolver := scope.NewTenantResolver(identity.Identity)
	var downstreamHits int
	var revokedBeforeUnix int64
	mw, err := propagation.Middleware(propagation.MiddlewareConfig{
		Signer:        verifierB,
		ScopeResolver: serviceBResolver,
		Validate: func(ctx context.Context, claims propagation.Claims) error {
			if _, err := memAuth.Check(ctx, claims.Principal, claims.TenantID); err != nil {
				return err
			}
			if revokedBeforeUnix > 0 && claims.IssuedAt <= revokedBeforeUnix {
				return errors.New("token issued before revocation cutoff")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Middleware: %v", err)
	}
	downstream := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstreamHits++
		if b, ok := scope.Current(r.Context()); !ok || b.Principal.ID != "alice" || b.Ref.TenantID != "t-alpha" {
			t.Fatalf("unexpected downstream binding: (%+v, %v)", b, ok)
		}
		w.WriteHeader(http.StatusOK)
	}))

	send := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "http://service-b/orders", nil)
		req.Header.Set(propagation.HeaderContext, token)
		rec := httptest.NewRecorder()
		downstream.ServeHTTP(rec, req)
		return rec.Code
	}

	t.Run("happy-active-authority-passes-validator-and-reaches-downstream", func(t *testing.T) {
		before := downstreamHits
		if code := send(tok); code != http.StatusOK {
			t.Fatalf("active status = %d, want 200", code)
		}
		if downstreamHits != before+1 {
			t.Fatal("expected downstream handler to be invoked once")
		}
	})

	t.Run("negative-revoked-principal-rejected-with-403-without-reaching-downstream", func(t *testing.T) {
		memAuth.Revoke("t-alpha", aliceRef)
		revokedBeforeUnix = clk.Now().Unix()
		before := downstreamHits
		if code := send(tok); code != http.StatusForbidden {
			t.Fatalf("revoked principal status = %d, want 403", code)
		}
		if downstreamHits != before {
			t.Fatal("revoked principal must never reach downstream handler")
		}
	})

	t.Run("boundary-regranted-still-rejects-pre-revocation-token-while-fresh-token-passes", func(t *testing.T) {
		// Re-grant alice with bumped revision "2" and advance clock past revocation cutoff.
		memAuth.Grant("t-alpha", aliceRef, "2")
		before := downstreamHits
		if code := send(tok); code != http.StatusForbidden {
			t.Fatalf("pre-revocation token status = %d, want 403", code)
		}
		if downstreamHits != before {
			t.Fatal("pre-revocation token must not reach downstream")
		}

		clk.Advance(5 * time.Second)
		freshCtx := actors.AsUser(t, "t-alpha", "alice")
		freshTok, err := signerA.SignFromContext(freshCtx)
		if err != nil {
			t.Fatalf("SignFromContext fresh: %v", err)
		}
		if code := send(freshTok); code != http.StatusOK {
			t.Fatalf("fresh post-regrant token status = %d, want 200", code)
		}
	})
}
