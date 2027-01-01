package filemanagement

import (
	"context"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type cursorDirectory struct {
	Store
	data []Entry
}

func (d cursorDirectory) ListChildren(context.Context, string) ([]Entry, error) { return d.data, nil }

func TestChildrenCursorRoundTrip(t *testing.T) {
	ctx, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}).Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{strings.Repeat("R&D ", 40) + "1.txt", strings.Repeat("&", 255)} {
		s := &Service{store: cursorDirectory{data: []Entry{{Kind: KindFile, ID: "a", NormalizedName: NormalizeName(name)}, {Kind: KindFile, ID: "b", NormalizedName: "z"}}}}
		first, err := s.ListVisibleChildrenPage(ctx, "", paging.PageRequest{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		second, err := s.ListVisibleChildrenPage(ctx, "", paging.PageRequest{Limit: 1, Cursor: first.NextCursor})
		if !ValidName(name) || !first.HasMore || first.NextCursor == "" || err != nil || len(second.Items) != 1 || second.Items[0].ID != "b" || second.HasMore {
			t.Errorf("name valid=%v bytes=%d more=%v cursor length=%d second page=%v", ValidName(name), len(name), first.HasMore, len(first.NextCursor), err)
		}
	}
}
