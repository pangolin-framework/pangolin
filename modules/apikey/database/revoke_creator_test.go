package database

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

type stubCreatorAuthority struct{}

func (stubCreatorAuthority) CheckCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) (string, error) {
	return "1", nil
}
func (stubCreatorAuthority) AuthorizeCreator(context.Context, scope.ScopeRef, scope.PrincipalRef, ...string) (string, error) {
	return "1", nil
}

func TestStoreRevokeCreatorBoundByUser(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))

	var revokedIDs []string
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		Clock:            clk,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: stubCreatorAuthority{},
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			revokedIDs = append(revokedIDs, keyID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t1 := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	bindUser := func(uid string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: uid}, "t-1", true
		}
		reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		out, err := reg.Bind(ctx, t1)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	aliceCtx := bindUser("alice")
	bobCtx := bindUser("bob")

	var _ policy.Authorizer = allowAllAuthz{}
	cbAlice, err := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "alice-delegated",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	indepAlice, err := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "alice-independent",
		Mode:        apikey.AuthorityModeIndependentService,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cbBob, err := svc.Create(bobCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "bob-delegated",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}

	n, err := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "scim.deprovision")
	if err != nil {
		t.Fatalf("RevokeCreatorBoundByUser: %v", err)
	}
	if n != 1 || len(revokedIDs) != 1 || revokedIDs[0] != cbAlice.Key.ID {
		t.Fatalf("revoked = (%d, %v), want 1 (%s)", n, revokedIDs, cbAlice.Key.ID)
	}
	// Repeating is a no-op.
	if n2, err := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "again"); err != nil || n2 != 0 {
		t.Fatalf("repeat revoke = (%d, %v), want 0", n2, err)
	}
	// Alice's independent key and Bob's creator-bound key stay active.
	if k, err := store.Get(ctx, t1, indepAlice.Key.ID); err != nil || k.RevokedAt != nil {
		t.Fatalf("independent key affected: %+v %v", k, err)
	}
	if k, err := store.Get(ctx, t1, cbBob.Key.ID); err != nil || k.RevokedAt != nil {
		t.Fatalf("bob key affected: %+v %v", k, err)
	}
	if k, err := store.Get(ctx, t1, cbAlice.Key.ID); err != nil || k.RevokedAt == nil || k.RevokeReason != "scim.deprovision" {
		t.Fatalf("alice creator_bound key not revoked properly: %+v %v", k, err)
	}
}
