package database

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestQuerySpecPostgresAndQuestionDialects(t *testing.T) {
	ctx := trustedContext(t, "t-1")
	spec := QuerySpec{
		Table:            "books",
		Alias:            "b",
		Columns:          []string{"id", "title", "version"},
		SoftDeleteColumn: "deleted_at",
		AllowedSorts:     map[string]string{"title": "title", "created": "created_at"},
		Sorts:            []SortField{{Field: "title", Desc: false}},
		Limit:            20,
		Offset:           10,
		Where: func(w *WhereBuilder) {
			w.Eq("status", "published")
		},
	}

	pgSQL, pgArgs, err := spec.BuildSelect(ctx, DollarDialect)
	if err != nil {
		t.Fatalf("BuildSelect postgres: %v", err)
	}
	wantPG := `SELECT "b"."id", "b"."title", "b"."version" FROM "books" AS "b" WHERE "b"."tenant_id" = $1 AND "b"."scope_kind" = $2 AND "b"."scope_id" = $3 AND "b"."deleted_at" IS NULL AND "b"."status" = $4 ORDER BY "b"."title" ASC LIMIT $5 OFFSET $6`
	if pgSQL != wantPG {
		t.Fatalf("unexpected PG SQL:\ngot:  %s\nwant: %s", pgSQL, wantPG)
	}
	if len(pgArgs) != 6 || pgArgs[0] != "t-1" || pgArgs[3] != "published" || pgArgs[4] != 20 || pgArgs[5] != 10 {
		t.Fatalf("unexpected PG args: %#v", pgArgs)
	}

	qSQL, qArgs, err := spec.BuildSelect(ctx, QuestionDialect)
	if err != nil {
		t.Fatalf("BuildSelect question: %v", err)
	}
	if strings.Contains(qSQL, "$1") || strings.Count(qSQL, "?") != 6 {
		t.Fatalf("unexpected QuestionDialect SQL: %s", qSQL)
	}
	if len(qArgs) != 6 {
		t.Fatalf("unexpected QuestionDialect args: %#v", qArgs)
	}

	// Disabling SoftDelete removes deleted_at IS NULL while keeping Owner.
	noSoftDelCtx, err := datafilter.WithDisabled(ctx, datafilter.SoftDelete)
	if err != nil {
		t.Fatalf("WithDisabled: %v", err)
	}
	noSoftDelSQL, _, err := spec.BuildSelect(noSoftDelCtx, DollarDialect)
	if err != nil {
		t.Fatalf("BuildSelect without SoftDelete: %v", err)
	}
	if strings.Contains(noSoftDelSQL, "deleted_at") {
		t.Fatalf("SoftDelete should be omitted when disabled: %s", noSoftDelSQL)
	}
	if !strings.Contains(noSoftDelSQL, `"b"."tenant_id" = $1`) {
		t.Fatalf("Owner predicate must still be enforced: %s", noSoftDelSQL)
	}
}

func TestQuerySpecFailClosedSecurityAndValidation(t *testing.T) {
	spec := QuerySpec{
		Table:   "books",
		Columns: []string{"id"},
	}
	if _, _, err := spec.BuildSelect(context.Background(), DollarDialect); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied without binding, got %v", err)
	}

	ctx := trustedContext(t, "t-1")

	badSort := spec
	badSort.AllowedSorts = map[string]string{"title": "title"}
	badSort.Sorts = []SortField{{Field: "title; DROP TABLE books"}}
	if _, _, err := badSort.BuildSelect(ctx, DollarDialect); !errors.Is(err, ErrDisallowedSort) {
		t.Fatalf("expected ErrDisallowedSort, got %v", err)
	}

	overLimit := spec
	overLimit.Limit = 500
	if _, _, err := overLimit.BuildSelect(ctx, DollarDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("expected ErrInvalidQuerySpec for over-limit, got %v", err)
	}
}

func TestBuildOptimisticUpdateEnforcesVersionGreaterThanZero(t *testing.T) {
	ctx := trustedContext(t, "t-1")
	spec := QuerySpec{
		Table:            "books",
		SoftDeleteColumn: "deleted_at",
		Where: func(w *WhereBuilder) {
			w.Eq("id", "b-1")
		},
	}

	if _, _, err := spec.BuildOptimisticUpdate(ctx, DollarDialect, []ColumnValue{{Column: "title", Value: "New"}}, "version", 0); !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("expected domain.ErrInvalidVersion for expected=0, got %v", err)
	}

	sqlStr, args, err := spec.BuildOptimisticUpdate(ctx, DollarDialect, []ColumnValue{{Column: "title", Value: "New"}}, "version", 3)
	if err != nil {
		t.Fatalf("BuildOptimisticUpdate: %v", err)
	}
	want := `UPDATE "books" SET "title" = $1, "version" = "version" + 1 WHERE "tenant_id" = $2 AND "scope_kind" = $3 AND "scope_id" = $4 AND "deleted_at" IS NULL AND "version" = $5 AND "id" = $6`
	if sqlStr != want {
		t.Fatalf("unexpected update SQL:\ngot:  %s\nwant: %s", sqlStr, want)
	}
	if len(args) != 6 || args[0] != "New" || args[4] != int64(3) || args[5] != "b-1" {
		t.Fatalf("unexpected update args: %#v", args)
	}
}
