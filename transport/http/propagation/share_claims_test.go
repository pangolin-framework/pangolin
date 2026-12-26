package propagation_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func TestShareClaimsPropagationAndValidation(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	if _, err := kr.EnsureActive(ctx, propagation.PurposePropagation, keyring.AlgHS256); err != nil {
		t.Fatal(err)
	}
	signer, err := propagation.NewSigner(kr, "svc-a", propagation.WithClock(clk), propagation.WithAllowedCallers("svc-a"))
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	baseCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	if err != nil {
		t.Fatal(err)
	}
	// WithShareClaims clears on empty inputs.
	cleared := propagation.WithShareClaims(propagation.WithShareClaims(baseCtx, "sl-1", "shk-1"), "", "shk-1")
	if _, _, ok := propagation.ShareClaimsFromContext(cleared); ok {
		t.Fatal("expected cleared share claims")
	}

	outCtx := propagation.WithShareClaims(baseCtx, "sl-123", "shk-xyz")
	tok, err := signer.SignFromContext(outCtx)
	if err != nil {
		t.Fatal(err)
	}

	mw, err := propagation.Middleware(propagation.MiddlewareConfig{Signer: signer, ScopeResolver: sReg})
	if err != nil {
		t.Fatal(err)
	}
	var gotLink, gotHolder string
	var gotOK bool
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLink, gotHolder, gotOK = propagation.ShareClaimsFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/shared", nil)
	req.Header.Set(propagation.HeaderContext, tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !gotOK || gotLink != "sl-123" || gotHolder != "shk-xyz" {
		t.Fatalf("code=%d got=(%q,%q,%v)", rec.Code, gotLink, gotHolder, gotOK)
	}

	// Partial share claim fails closed.
	partialTok, _ := signer.Sign(ctx, propagation.Claims{
		CallerService: "svc-a",
		IssuedAt:      clk.Now().Unix(),
		ExpiresAt:     clk.Now().Add(30 * time.Second).Unix(),
		Principal:     scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"},
		TenantID:      "t-1",
		Scope:         scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"},
		ShareLinkID:   "sl-only",
	})
	if _, err := signer.Verify(ctx, partialTok); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatalf("partial share claim = %v, want ErrInvalidToken", err)
	}
	// Oversized share claim fails closed.
	bigTok, _ := signer.Sign(ctx, propagation.Claims{
		CallerService:  "svc-a",
		IssuedAt:       clk.Now().Unix(),
		ExpiresAt:      clk.Now().Add(30 * time.Second).Unix(),
		Principal:      scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"},
		TenantID:       "t-1",
		Scope:          scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"},
		ShareLinkID:    strings.Repeat("a", 257),
		ShareHolderKey: "shk",
	})
	if _, err := signer.Verify(ctx, bigTok); !errors.Is(err, propagation.ErrInvalidToken) {
		t.Fatalf("oversized share claim = %v, want ErrInvalidToken", err)
	}
}
