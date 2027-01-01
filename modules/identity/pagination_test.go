package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type legacyAccountStore struct{ *modid.MemoryStore }

func (l legacyAccountStore) ListAccounts(ctx context.Context, tid string, s modid.AccountState) ([]modid.Account, error) {
	return l.MemoryStore.ListAccounts(ctx, tid, s)
}

func TestIdentityListAccountsPageAndCursorGuards(t *testing.T) {
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	mem := modid.NewMemoryStore()
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgHS256,
	}))
	svc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return base }),
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"u1", "u2", "u3", "u4"} {
		_ = mem.CreateAccount(context.Background(), modid.Account{
			ID:        id,
			TenantID:  "t1",
			Username:  id,
			Email:     id + "@example.com",
			State:     modid.StateActive,
			Revision:  1,
			CreatedAt: base.Add(time.Duration(i/2) * time.Minute),
			UpdatedAt: base,
		}, "t1")
	}
	_ = mem.CreateAccount(context.Background(), modid.Account{
		ID: "u_other", TenantID: "t2", Username: "u_other", Email: "o@example.com",
		State: modid.StateActive, Revision: 1, CreatedAt: base, UpdatedAt: base,
	}, "t2")

	t1Ctx := bindTenantScope(t, "t1", "admin")
	t2Ctx := bindTenantScope(t, "t2", "admin")
	allow := allowAllAuthz{}

	p1, err := svc.ListAccountsPage(t1Ctx, allow, modid.StateActive, paging.PageRequest{Limit: 2})
	if err != nil || p1.Total != 4 || !p1.HasMore || len(p1.Items) != 2 || p1.Items[0].ID != "u1" || p1.Items[1].ID != "u2" {
		t.Fatalf("p1 unexpected: %+v err=%v", p1, err)
	}
	p2, err := svc.ListAccountsPage(t1Ctx, allow, modid.StateActive, paging.PageRequest{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || p2.HasMore || len(p2.Items) != 2 || p2.Items[0].ID != "u3" || p2.Items[1].ID != "u4" {
		t.Fatalf("p2 unexpected: %+v err=%v", p2, err)
	}
	pOff, err := svc.ListAccountsPage(t1Ctx, allow, modid.StateActive, paging.PageRequest{Limit: 2, Offset: 2})
	if err != nil || len(pOff.Items) != 2 || pOff.Items[0].ID != "u3" {
		t.Fatalf("pOff unexpected: %+v err=%v", pOff, err)
	}

	// Cross-tenant and cross-filter cursor replay fail closed.
	if _, err := svc.ListAccountsPage(t2Ctx, allow, modid.StateActive, paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("cross-tenant cursor should fail: %v", err)
	}
	if _, err := svc.ListAccountsPage(t1Ctx, allow, modid.StatePending, paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("cross-state cursor should fail: %v", err)
	}
	if _, err := svc.ListAccountsPage(t1Ctx, allow, "bogus", paging.PageRequest{}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("invalid state should fail: %v", err)
	}
	if _, err := svc.ListAccountsPage(t1Ctx, denyAllAuthz{}, "", paging.PageRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied should fail: %v", err)
	}

	// Legacy Store fallback without AccountPageStore still works via SlicePage.
	legacySvc, _ := modid.NewService(modid.Config{
		Store:    legacyAccountStore{mem},
		KeyRing:  krMgr,
		Issuer:   "https://id.test",
		Audience: "api",
	})
	lp, err := legacySvc.ListAccountsPage(t1Ctx, allow, modid.StateActive, paging.PageRequest{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || len(lp.Items) != 2 || lp.Items[0].ID != "u3" {
		t.Fatalf("legacy fallback unexpected: %+v err=%v", lp, err)
	}
}

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

type denyAllAuthz struct{}

func (denyAllAuthz) Authorize(context.Context, string) error { return scope.ErrDenied }

type staticTenantProv struct{}

func (staticTenantProv) Kinds() []string { return []string{"tenant"} }
func (staticTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (staticTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindTenantScope(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}, staticTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}
