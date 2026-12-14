package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestStoreListPageFiltersKeysetAndErrors(t *testing.T) {
	ctx := context.Background()
	store, db := openTestStore(t)
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	created := now.Add(-time.Hour)
	for i, k := range []struct {
		id      string
		creator scope.PrincipalRef
		mode    apikey.AuthorityMode
		revoked *time.Time
		expires *time.Time
	}{
		{"k1", alice, apikey.AuthorityModeIndependentService, nil, nil},
		{"k2", alice, apikey.AuthorityModeCreatorBound, nil, nil},
		{"k3", bob, apikey.AuthorityModeIndependentService, &past, nil},
		{"k4", bob, apikey.AuthorityModeIndependentService, nil, &past},
	} {
		at := created.Add(time.Duration(i) * time.Second)
		if err := store.Create(ctx, apikey.APIKey{
			ID: k.id, Scope: target, Name: k.id, Prefix: "p_" + k.id, SecretHash: apikey.HashSecret(k.id),
			Creator: k.creator, AuthorityMode: k.mode, Permissions: []string{"x"},
			RevokedAt: k.revoked, ExpiresAt: k.expires, CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	idsOf := func(keys []apikey.APIKey) []string {
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = k.ID
		}
		return out
	}
	check := func(name string, q apikey.PageQuery, want []string, wantTotal int64) {
		t.Helper()
		if q.Now.IsZero() {
			q.Now = now
		}
		got, total, err := store.ListPage(ctx, target, q)
		if err != nil || total != wantTotal || len(got) != len(want) {
			t.Fatalf("%s = %v total=%d err=%v; want %v total=%d", name, idsOf(got), total, err, want, wantTotal)
		}
		for i := range want {
			if got[i].ID != want[i] {
				t.Fatalf("%s = %v; want %v", name, idsOf(got), want)
			}
		}
	}
	check("all", apikey.PageQuery{Limit: 10}, []string{"k4", "k3", "k2", "k1"}, 4)
	check("limit-offset", apikey.PageQuery{Limit: 2, Offset: 1}, []string{"k3", "k2"}, 4)
	k3, err := store.Get(ctx, target, "k3")
	if err != nil {
		t.Fatal(err)
	}
	check("after-k3", apikey.PageQuery{Limit: 10, After: &apikey.PageCursor{CreatedAt: k3.CreatedAt, ID: k3.ID}}, []string{"k2", "k1"}, 4)
	check("creator-alice", apikey.PageQuery{Limit: 10, Creator: &alice}, []string{"k2", "k1"}, 2)
	check("mode-bound", apikey.PageQuery{Limit: 10, Mode: apikey.AuthorityModeCreatorBound}, []string{"k2"}, 1)
	check("active", apikey.PageQuery{Limit: 10, Status: apikey.StatusActive}, []string{"k2", "k1"}, 2)
	check("expired", apikey.PageQuery{Limit: 10, Status: apikey.StatusExpired}, []string{"k4"}, 1)
	check("revoked", apikey.PageQuery{Limit: 10, Status: apikey.StatusRevoked, Creator: &bob}, []string{"k3"}, 1)

	// Corrupt row data fails closed instead of returning a partial page.
	if _, err := db.ExecContext(ctx, "UPDATE pangolin_security_api_keys SET permissions_json = 'bad' WHERE id = 'k1'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListPage(ctx, target, apikey.PageQuery{Limit: 10, Now: now}); err == nil {
		t.Fatal("corrupt row accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.ListPage(canceled, target, apikey.PageQuery{Limit: 1, Now: now}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context = %v", err)
	}
	_ = db.Close()
	if _, _, err := store.ListPage(ctx, target, apikey.PageQuery{Limit: 1, Now: now}); err == nil {
		t.Fatal("closed database accepted")
	}
}
