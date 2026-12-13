package oidc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestReviewProviderCASRejectsStaleWritersAndDeleteRetainsRevocationEvidence(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(clock.SentinelTime)
	svc, store, _, roles := setupAuditOIDCEnv(t, clk, map[string]*localTestIdP{})
	p := oidc.ProviderConfig{TenantID: "t1", ID: "p", Name: "Provider", IssuerURL: "https://issuer.example", ClientID: "client", Generation: 1, Revision: 1, Incarnation: "incarnation-1", CreatedAt: clk.Now(), UpdatedAt: clk.Now(), Enabled: true}
	if err := store.CompareAndSwapProvider(ctx, p, 0); err != nil {
		t.Fatal(err)
	}
	stale := p
	p.Generation, p.Revision = 2, 2
	p.IssuerURL = "https://rotated.example"
	p.UpdatedAt = clk.Now().Add(time.Second)
	if err := store.CompareAndSwapProvider(ctx, p, 1); err != nil {
		t.Fatal(err)
	}
	stale.Generation, stale.Revision = 2, 2
	stale.IssuerURL = "https://stale.example"
	if err := store.CompareAndSwapProvider(ctx, stale, 1); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("stale rotation=%v", err)
	}
	stale.Generation = 1
	if err := store.CompareAndSwapProvider(ctx, stale, 1); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("stale ordinary save=%v", err)
	}
	got, err := store.GetProvider(ctx, "t1", "p")
	if err != nil || got.Generation != 2 || got.IssuerURL != p.IssuerURL {
		t.Fatalf("trust regressed: %+v %v", got, err)
	}
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	principal := scope.PrincipalRef{Kind: "user", ID: "account"}
	if _, err := roles.CreateRole(ctx, policy.Role{Scope: owner, ID: "editor", Name: "Editor"}); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"subject-a", "subject-b"} {
		if err := store.CreateLink(ctx, oidc.ExternalLink{LinkID: "legacy_" + subject, TenantID: "t1", ProviderID: "p", ProviderGeneration: 2, IssuerURL: p.IssuerURL, ExternalSubject: subject, AccountID: "account", SyncedRoles: []string{"editor"}, LinkedAt: clk.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, subject := range []string{"subject-a", "subject-b"} {
		if err := roles.SyncOriginRoles(ctx, owner, principal, oidc.LinkRoleOrigin("p", 2, subject), []string{"editor"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := svc.DeleteProvider(ctx, "t1", "p"); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("delete discarded bound trust evidence: %v", err)
	}
	if err := store.DeleteProvider(ctx, "t1", "p"); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("store delete bypassed bound-link protection: %v", err)
	}
	if err := svc.UnbindAccountLinkForGeneration(ctx, "t1", "account", "p", 2, "subject-a"); err != nil {
		t.Fatal(err)
	}
	if assigned, err := roles.PrincipalRoleIDs(ctx, owner, principal); err != nil || len(assigned) != 1 {
		t.Fatalf("sibling grant lost: %v %v", assigned, err)
	}
	if err := svc.UnbindAccountLinkForGeneration(ctx, "t1", "account", "p", 2, "subject-b"); err != nil {
		t.Fatal(err)
	}
	if assigned, err := roles.PrincipalRoleIDs(ctx, owner, principal); err != nil || len(assigned) != 0 {
		t.Fatalf("last grant retained: %v %v", assigned, err)
	}
	if err := svc.DeleteProvider(ctx, "t1", "p"); err != nil {
		t.Fatal(err)
	}
}
