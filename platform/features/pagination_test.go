package features_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/platform/features"
)

func TestListEditionsPageMemoryCachedAndLegacy(t *testing.T) {
	ctx := context.Background()
	mem := features.NewMemoryEditionStore()
	for _, ed := range []features.Edition{
		{ID: "e3", Code: "pro", DisplayName: "Pro", Features: map[string]string{"f": "true"}},
		{ID: "e1", Code: "free", DisplayName: "Free", Features: map[string]string{}},
		{ID: "e2", Code: "free", DisplayName: "Free Legacy", Features: map[string]string{}},
		{ID: "e4", Code: "starter", DisplayName: "Starter", Features: map[string]string{"f": "false"}},
	} {
		// Allow duplicate codes? MemoryEditionStore rejects dup code; use unique codes.
		_ = ed
	}
	for _, ed := range []features.Edition{
		{ID: "e1", Code: "a-free", DisplayName: "Free", Features: map[string]string{"f": "false"}},
		{ID: "e2", Code: "b-starter", DisplayName: "Starter", Features: map[string]string{}},
		{ID: "e3", Code: "c-pro", DisplayName: "Pro", Features: map[string]string{"f": "true"}},
		{ID: "e4", Code: "d-ent", DisplayName: "Enterprise", Features: map[string]string{"f": "true"}},
	} {
		if err := mem.UpsertEdition(ctx, ed); err != nil {
			t.Fatal(err)
		}
	}
	cached, err := features.NewCachedEditionStore(mem, nil)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := features.ListEditionsPage(ctx, cached, paging.PageRequest{Limit: 2})
	if err != nil || p1.Total != 4 || !p1.HasMore || p1.Items[0].ID != "e1" || p1.Items[1].ID != "e2" {
		t.Fatalf("p1: %+v err=%v", p1, err)
	}
	p2, err := features.ListEditionsPage(ctx, cached, paging.PageRequest{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || p2.HasMore || p2.Items[0].ID != "e3" || p2.Items[1].ID != "e4" {
		t.Fatalf("p2: %+v err=%v", p2, err)
	}
	if _, err := features.ListEditionsPage(ctx, cached, paging.PageRequest{Cursor: "bad-cursor"}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("bad cursor should fail: %v", err)
	}
	if _, err := features.ListEditionsPage(ctx, nil, paging.PageRequest{}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("nil store should fail: %v", err)
	}
	if _, err := features.ListEditionsPage(ctx, cached, paging.PageRequest{Limit: 9999}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("over-limit should fail: %v", err)
	}
	if pOff, err := features.ListEditionsPage(ctx, cached, paging.PageRequest{Limit: 2, Offset: 2}); err != nil || len(pOff.Items) != 2 || pOff.Items[0].ID != "e3" {
		t.Fatalf("offset page: %+v err=%v", pOff, err)
	}
	// Non-paged inner store exercises CachedEditionStore and ListEditionsPage fallbacks.
	type legacyEditionStore struct{ features.EditionStore }
	leg := legacyEditionStore{mem}
	cachedLeg, err := features.NewCachedEditionStore(leg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cachedLeg.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 0}); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("cachedLeg invalid query: %v", err)
	}
	c1, _, err := cachedLeg.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2})
	if err != nil || len(c1) != 2 {
		t.Fatalf("cachedLeg p1: %+v err=%v", c1, err)
	}
	c2, _, err := cachedLeg.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2, After: &features.EditionCursor{Code: c1[1].Code, ID: c1[1].ID}})
	if err != nil || len(c2) != 2 {
		t.Fatalf("cachedLeg p2: %+v err=%v", c2, err)
	}
	cOff, _, err := cachedLeg.ListEditionsPage(ctx, features.EditionPageQuery{Limit: 2, Offset: 2})
	if err != nil || len(cOff) != 2 {
		t.Fatalf("cachedLeg offset: %+v err=%v", cOff, err)
	}
	lp1, err := features.ListEditionsPage(ctx, leg, paging.PageRequest{Limit: 2})
	if err != nil || len(lp1.Items) != 2 {
		t.Fatalf("legacy p1: %+v err=%v", lp1, err)
	}
	if lp2, err := features.ListEditionsPage(ctx, leg, paging.PageRequest{Limit: 2, Cursor: lp1.NextCursor}); err != nil || len(lp2.Items) != 2 {
		t.Fatalf("legacy p2: %+v err=%v", lp2, err)
	}
}
