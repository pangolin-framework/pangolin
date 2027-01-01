package apikey_test

import (
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type pageFixture struct {
	svc   *apikey.Service
	store apikey.Store
	now   time.Time
	// expected holds tenant t1 key IDs in created_at DESC, id ASC order.
	expected []apikey.APIKey
}

func newPageFixture(t *testing.T) pageFixture {
	t.Helper()
	store := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		DefaultMode:      apikey.AuthorityModeIndependentService,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeIndependentService, apikey.AuthorityModeCreatorBound},
		CreatorAuthority: allowCreatorAuthority{},
		Clock:            clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	base := now.Add(-48 * time.Hour)
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)
	mk := func(id string, target scope.ScopeRef, creator scope.PrincipalRef, created time.Time, mode apikey.AuthorityMode, revoked, expires *time.Time) apikey.APIKey {
		return apikey.APIKey{
			ID: id, Scope: target, Name: id, Prefix: "pgak_" + id, SecretHash: apikey.HashSecret("secret-" + id),
			Creator: creator, AuthorityMode: mode, Permissions: []string{"books.read"},
			ExpiresAt: expires, RevokedAt: revoked, CreatedAt: created, UpdatedAt: created,
		}
	}
	keys := []apikey.APIKey{
		// Three keys share one created_at: id ASC breaks the tie.
		mk("ak_c", t1, alice, base.Add(time.Minute), apikey.AuthorityModeIndependentService, nil, nil),
		mk("ak_a", t1, alice, base.Add(time.Minute), apikey.AuthorityModeIndependentService, nil, nil),
		mk("ak_b", t1, alice, base.Add(time.Minute), apikey.AuthorityModeIndependentService, nil, &future),
		mk("ak_d", t1, alice, base.Add(2*time.Minute), apikey.AuthorityModeCreatorBound, nil, nil),
		mk("ak_e", t1, bob, base.Add(3*time.Minute), apikey.AuthorityModeIndependentService, nil, nil),
		mk("ak_f", t1, bob, base.Add(4*time.Minute+500*time.Microsecond), apikey.AuthorityModeIndependentService, &past, nil),
		mk("ak_g", t1, alice, base.Add(5*time.Minute), apikey.AuthorityModeIndependentService, nil, &past),
		mk("ak_h", t1, bob, base.Add(6*time.Minute), apikey.AuthorityModeIndependentService, nil, nil),
		mk("ak_x", t2, alice, base.Add(7*time.Minute), apikey.AuthorityModeIndependentService, nil, nil),
	}
	for _, k := range keys {
		if err := store.Create(context.Background(), k); err != nil {
			t.Fatal(err)
		}
	}
	var expected []apikey.APIKey
	for _, k := range keys {
		if k.Scope == t1 {
			expected = append(expected, k)
		}
	}
	sort.Slice(expected, func(i, j int) bool {
		if !expected[i].CreatedAt.Equal(expected[j].CreatedAt) {
			return expected[i].CreatedAt.After(expected[j].CreatedAt)
		}
		return expected[i].ID < expected[j].ID
	})
	return pageFixture{svc: svc, store: store, now: now, expected: expected}
}

type allowCreatorAuthority struct{}

func (allowCreatorAuthority) CheckCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) (string, error) {
	return "1", nil
}
func (allowCreatorAuthority) AuthorizeCreator(context.Context, scope.ScopeRef, scope.PrincipalRef, ...string) (string, error) {
	return "1", nil
}

func ids(keys []apikey.APIKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.ID
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAPIKeyListPageCursorAndOffsetTraversal(t *testing.T) {
	f := newPageFixture(t)
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1")
	read := fixedAuthz{allowed: []string{apikey.PermissionRead}}
	want := ids(f.expected)

	var got []string
	req := apikey.ListRequest{Limit: 3}
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("cursor traversal did not terminate")
		}
		page, err := f.svc.ListPage(ctx, read, req)
		if err != nil {
			t.Fatalf("ListPage: %v", err)
		}
		if page.Total != int64(len(want)) || page.Limit != 3 || len(page.Items) > 3 {
			t.Fatalf("page meta total=%d limit=%d items=%d", page.Total, page.Limit, len(page.Items))
		}
		for _, k := range page.Items {
			if k.SecretHash != "" || k.PrevSecretHash != "" {
				t.Fatalf("secret hash leaked for %s", k.ID)
			}
		}
		got = append(got, ids(page.Items)...)
		if !page.HasMore {
			if page.NextCursor != "" {
				t.Fatal("last page carries a cursor")
			}
			break
		}
		req = apikey.ListRequest{Limit: 3, Cursor: page.NextCursor}
	}
	if !equalStrings(got, want) {
		t.Fatalf("cursor traversal = %v, want %v", got, want)
	}

	page, err := f.svc.ListPage(ctx, read, apikey.ListRequest{Limit: 3, Offset: 3})
	if err != nil || !equalStrings(ids(page.Items), want[3:6]) || page.Offset != 3 {
		t.Fatalf("offset page = %v, %v; want %v", ids(page.Items), err, want[3:6])
	}
	// An exactly full last page reports no more pages.
	page, err = f.svc.ListPage(ctx, read, apikey.ListRequest{Limit: len(want)})
	if err != nil || page.HasMore || len(page.Items) != len(want) {
		t.Fatalf("exact page = %d items hasMore=%v err=%v", len(page.Items), page.HasMore, err)
	}
	page, err = f.svc.ListPage(ctx, read, apikey.ListRequest{})
	if err != nil || page.Limit != apikey.DefaultPageLimit || len(page.Items) != len(want) {
		t.Fatalf("default page = %+v, %v", page, err)
	}
	// Another tenant sees only its own key.
	t2 := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t2")
	page, err = f.svc.ListPage(t2, read, apikey.ListRequest{})
	if err != nil || page.Total != 1 || page.Items[0].ID != "ak_x" {
		t.Fatalf("t2 page = %v total=%d err=%v", ids(page.Items), page.Total, err)
	}
	// Empty result.
	t3 := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t3")
	page, err = f.svc.ListPage(t3, read, apikey.ListRequest{})
	if err != nil || page.Total != 0 || len(page.Items) != 0 || page.HasMore {
		t.Fatalf("empty page = %+v, %v", page, err)
	}
}

func TestAPIKeyListPageFilters(t *testing.T) {
	f := newPageFixture(t)
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1")
	read := fixedAuthz{allowed: []string{apikey.PermissionRead}}
	for _, tc := range []struct {
		req  apikey.ListRequest
		want []string
	}{
		{apikey.ListRequest{Status: apikey.StatusRevoked}, []string{"ak_f"}},
		{apikey.ListRequest{Status: apikey.StatusExpired}, []string{"ak_g"}},
		{apikey.ListRequest{Status: apikey.StatusActive}, []string{"ak_h", "ak_e", "ak_d", "ak_a", "ak_b", "ak_c"}},
		{apikey.ListRequest{Mode: apikey.AuthorityModeCreatorBound}, []string{"ak_d"}},
		{apikey.ListRequest{Status: apikey.StatusActive, Mode: apikey.AuthorityModeIndependentService, Limit: 2}, []string{"ak_h", "ak_e"}},
	} {
		page, err := f.svc.ListPage(ctx, read, tc.req)
		if err != nil || !equalStrings(ids(page.Items), tc.want) {
			t.Fatalf("filter %+v = %v, %v; want %v", tc.req, ids(page.Items), err, tc.want)
		}
	}
}

func TestAPIKeyListByCreatorPageAuthorization(t *testing.T) {
	f := newPageFixture(t)
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	aliceCtx := bindPrincipal(t, alice, "t1")
	page, err := f.svc.ListByCreatorPage(aliceCtx, nil, alice, apikey.ListRequest{Limit: 2})
	if err != nil || page.Total != 5 || !page.HasMore {
		t.Fatalf("self page = %v total=%d err=%v", ids(page.Items), page.Total, err)
	}
	next, err := f.svc.ListByCreatorPage(aliceCtx, nil, alice, apikey.ListRequest{Limit: 2, Cursor: page.NextCursor})
	if err != nil || !equalStrings(ids(next.Items), []string{"ak_a", "ak_b"}) {
		t.Fatalf("self next page = %v, %v", ids(next.Items), err)
	}
	// A creator cursor cannot continue another creator's listing.
	if _, err := f.svc.ListByCreatorPage(aliceCtx, fixedAuthz{allowed: []string{apikey.PermissionRead}}, bob, apikey.ListRequest{Cursor: page.NextCursor}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("cross-creator cursor = %v", err)
	}
	if _, err := f.svc.ListByCreatorPage(aliceCtx, nil, bob, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("other creator without authz = %v", err)
	}
	if _, err := f.svc.ListByCreatorPage(aliceCtx, fixedAuthz{}, bob, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("other creator without read = %v", err)
	}
	page, err = f.svc.ListByCreatorPage(aliceCtx, fixedAuthz{allowed: []string{apikey.PermissionRead}}, bob, apikey.ListRequest{})
	if err != nil || !equalStrings(ids(page.Items), []string{"ak_h", "ak_f", "ak_e"}) {
		t.Fatalf("bob page = %v, %v", ids(page.Items), err)
	}
	if _, err := f.svc.ListByCreatorPage(aliceCtx, nil, scope.PrincipalRef{}, apikey.ListRequest{}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("empty creator = %v", err)
	}
	if _, err := f.svc.ListByCreatorPage(context.Background(), nil, alice, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound context = %v", err)
	}
}

func TestAPIKeyListPageRejectsInvalidAndReplayedRequests(t *testing.T) {
	f := newPageFixture(t)
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1")
	read := fixedAuthz{allowed: []string{apikey.PermissionRead}}
	first, err := f.svc.ListPage(ctx, read, apikey.ListRequest{Limit: 2})
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	t2 := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t2")
	for name, tc := range map[string]struct {
		ctx context.Context
		req apikey.ListRequest
	}{
		"limit-too-large":     {ctx, apikey.ListRequest{Limit: apikey.MaxPageLimit + 1}},
		"limit-negative":      {ctx, apikey.ListRequest{Limit: -1}},
		"offset-negative":     {ctx, apikey.ListRequest{Offset: -1}},
		"offset-too-deep":     {ctx, apikey.ListRequest{Offset: apikey.MaxPageOffset + 1}},
		"offset-and-cursor":   {ctx, apikey.ListRequest{Offset: 1, Cursor: first.NextCursor}},
		"bad-status":          {ctx, apikey.ListRequest{Status: "deleted"}},
		"bad-mode":            {ctx, apikey.ListRequest{Mode: "root"}},
		"cross-tenant-cursor": {t2, apikey.ListRequest{Cursor: first.NextCursor}},
		"cross-filter-cursor": {ctx, apikey.ListRequest{Status: apikey.StatusActive, Cursor: first.NextCursor}},
		"garbage-cursor":      {ctx, apikey.ListRequest{Cursor: "!!not-base64!!"}},
		"tampered-cursor":     {ctx, apikey.ListRequest{Cursor: first.NextCursor[:len(first.NextCursor)-2] + "AA"}},
		"oversized-cursor":    {ctx, apikey.ListRequest{Cursor: string(make([]byte, 600))}},
		"json-but-not-cursor": {ctx, apikey.ListRequest{Cursor: "eyJ4IjoxfQ"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.svc.ListPage(tc.ctx, read, tc.req); !errors.Is(err, apikey.ErrInvalid) {
				t.Fatalf("%s = %v, want ErrInvalid", name, err)
			}
		})
	}
	if _, err := f.svc.ListPage(ctx, fixedAuthz{}, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("missing read permission = %v", err)
	}
	var nilSvc *apikey.Service
	if _, err := nilSvc.ListPage(ctx, read, apikey.ListRequest{}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nil service = %v", err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for name, q := range map[string]apikey.PageQuery{
		"zero-limit": {Limit: 0},
		"neg-offset": {Limit: 1, Offset: -1},
		"bad-status": {Limit: 1, Status: "x"},
		"bad-mode":   {Limit: 1, Mode: "x"},
	} {
		if _, _, err := f.store.ListPage(ctx, t1, q); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("store %s = %v", name, err)
		}
	}
	if _, _, err := f.store.ListPage(ctx, scope.ScopeRef{}, apikey.PageQuery{Limit: 1}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("store invalid target = %v", err)
	}
}

func TestAPIKeyListPageLegacyCursorWireCompatibility(t *testing.T) {
	// Verify v0.8.2 raw base64url JSON format {"t":...,"i":...,"b":...} continues
	// to round-trip after refactoring onto application/paging helpers.
	f := newPageFixture(t)
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1")
	read := fixedAuthz{allowed: []string{apikey.PermissionRead}}
	first, err := f.svc.ListPage(ctx, read, apikey.ListRequest{Limit: 2})
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first page: %+v err=%v", first, err)
	}
	if strings.Contains(first.NextCursor, ".") {
		t.Fatalf("legacy apikey cursor must remain unsigned raw base64url JSON, got %q", first.NextCursor)
	}
	second, err := f.svc.ListPage(ctx, read, apikey.ListRequest{Limit: 2, Cursor: first.NextCursor})
	if err != nil || !equalStrings(ids(second.Items), ids(f.expected[2:4])) {
		t.Fatalf("legacy cursor continuation failed: got=%v want=%v err=%v", ids(second.Items), ids(f.expected[2:4]), err)
	}
	// Malformed timestamp, zero timestamp, blank ID, and wrong binding in raw JSON cursor must fail closed.
	for name, raw := range map[string]string{
		"bad-time":   `{"t":"not-a-time","i":"ak_1","b":"abc"}`,
		"zero-time":  `{"t":"0001-01-01T00:00:00Z","i":"ak_1","b":"abc"}`,
		"blank-id":   `{"t":"2026-12-14T09:00:00Z","i":"  ","b":"abc"}`,
		"wrong-bind": `{"t":"2026-12-14T09:00:00Z","i":"ak_1","b":"wrong"}`,
	} {
		tok := base64.RawURLEncoding.EncodeToString([]byte(raw))
		if _, err := f.svc.ListPage(ctx, read, apikey.ListRequest{Cursor: tok}); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("%s: expected ErrInvalid, got %v", name, err)
		}
	}
	// Cross-scope and cross-creator rows returned by a misbehaving store fail closed.
	t2Scope := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	badStore := stubPageStore{
		Store: f.store,
		items: []apikey.APIKey{{ID: "ak_bad", Scope: t2Scope, Creator: bob, CreatedAt: f.now}},
		total: 1,
	}
	badSvc, err := apikey.NewService(apikey.Config{
		Store: badStore, DefaultMode: apikey.AuthorityModeIndependentService,
		AllowedModes: []apikey.AuthorityMode{apikey.AuthorityModeIndependentService},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badSvc.ListPage(ctx, read, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-scope store row: got %v, want ErrDenied", err)
	}
	if _, err := badSvc.ListByCreatorPage(ctx, read, alice, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-creator store row: got %v, want ErrDenied", err)
	}
	boom := errors.New("db boom")
	errStore := stubPageStore{Store: f.store, err: boom}
	errSvc, err := apikey.NewService(apikey.Config{
		Store: errStore, DefaultMode: apikey.AuthorityModeIndependentService,
		AllowedModes: []apikey.AuthorityMode{apikey.AuthorityModeIndependentService},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := errSvc.ListPage(ctx, read, apikey.ListRequest{}); !errors.Is(err, boom) {
		t.Fatalf("store error propagation: got %v, want %v", err, boom)
	}
	if _, err := errSvc.ListByCreatorPage(ctx, read, alice, apikey.ListRequest{}); !errors.Is(err, boom) {
		t.Fatalf("creator store error propagation: got %v, want %v", err, boom)
	}
	if _, err := f.svc.ListPage(context.Background(), read, apikey.ListRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound ListPage: got %v, want ErrDenied", err)
	}
}

type stubPageStore struct {
	apikey.Store
	items []apikey.APIKey
	total int64
	err   error
}

func (s stubPageStore) ListPage(context.Context, scope.ScopeRef, apikey.PageQuery) ([]apikey.APIKey, int64, error) {
	return s.items, s.total, s.err
}
