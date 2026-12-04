package database_test

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestPGL003BuildOptimisticUpdateRejectsMaxInt64Overflow(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	spec := database.QuerySpec{
		Table:     "books",
		OwnerMode: database.OwnerModeTenantOnly,
	}
	sets := []database.ColumnValue{{Column: "title", Value: "Clean"}}

	if _, _, err := spec.BuildOptimisticUpdate(ctx, database.PostgresDialect, sets, "version", math.MaxInt64); !errors.Is(err, domain.ErrVersionOverflow) {
		t.Fatalf("expected ErrVersionOverflow for MaxInt64, got %v", err)
	}
	if _, _, err := spec.BuildOptimisticUpdate(ctx, database.SQLiteDialect, sets, "version", math.MaxInt64-1); err != nil {
		t.Fatalf("expected MaxInt64-1 to succeed, got %v", err)
	}
}
