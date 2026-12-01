package database

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testBookEntity struct {
	ID    string
	Title string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func TestEntityMetaAutoDetectsCapabilitiesAndSwitchesEnginesByConfig(t *testing.T) {
	meta := MustEntityMeta[*testBookEntity](EntityConfig{
		Table:        "books",
		Alias:        "b",
		AllowedSorts: map[string]string{"title": "title"},
	})
	if !meta.IsSoftDeletable() || !meta.IsVersioned() {
		t.Fatalf("expected EntityMeta to auto-detect SoftDeleteEntity and VersionedEntity")
	}

	ctx := trustedContext(t, "t-1")

	// Zero code change: switch SQL engine purely via configuration.
	cases := []struct {
		driver       string
		wantEngine   Engine
		wantSelect   string
		wantInsIgn   string
	}{
		{
			driver:     "postgres",
			wantEngine: EnginePostgres,
			wantSelect: `SELECT "b"."id", "b"."title" FROM "books" AS "b" WHERE "b"."tenant_id" = $1 AND "b"."scope_kind" = $2 AND "b"."scope_id" = $3 AND "b"."deleted_at" IS NULL AND "b"."status" = $4 ORDER BY "b"."title" ASC LIMIT $5`,
			wantInsIgn: `INSERT INTO "books" ("tenant_id", "scope_kind", "scope_id", "id", "title", "version") VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		},
		{
			driver:     "mysql",
			wantEngine: EngineMySQL,
			wantSelect: "SELECT `b`.`id`, `b`.`title` FROM `books` AS `b` WHERE `b`.`tenant_id` = ? AND `b`.`scope_kind` = ? AND `b`.`scope_id` = ? AND `b`.`deleted_at` IS NULL AND `b`.`status` = ? ORDER BY `b`.`title` ASC LIMIT ?",
			wantInsIgn: "INSERT IGNORE INTO `books` (`tenant_id`, `scope_kind`, `scope_id`, `id`, `title`, `version`) VALUES (?, ?, ?, ?, ?, ?)",
		},
		{
			driver:     "sqlite",
			wantEngine: EngineSQLite,
			wantSelect: "SELECT `b`.`id`, `b`.`title` FROM `books` AS `b` WHERE `b`.`tenant_id` = ? AND `b`.`scope_kind` = ? AND `b`.`scope_id` = ? AND `b`.`deleted_at` IS NULL AND `b`.`status` = ? ORDER BY `b`.`title` ASC LIMIT ?",
			wantInsIgn: "INSERT OR IGNORE INTO `books` (`tenant_id`, `scope_kind`, `scope_id`, `id`, `title`, `version`) VALUES (?, ?, ?, ?, ?, ?)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.driver, func(t *testing.T) {
			reader, err := config.NewLoader(nil).Load([]config.Source{
				{Name: "environment", Values: map[string]string{"database.driver": tc.driver}},
			})
			if err != nil {
				t.Fatalf("config load: %v", err)
			}
			dialect, err := DialectFromConfig(reader, "database.driver")
			if err != nil {
				t.Fatalf("DialectFromConfig(%s): %v", tc.driver, err)
			}
			if dialect.Engine != tc.wantEngine {
				t.Fatalf("engine = %s, want %s", dialect.Engine, tc.wantEngine)
			}

			selSQL, selArgs, err := meta.Select("id", "title").
				Where(func(w *WhereBuilder) { w.Eq("status", "published") }).
				OrderBy("title", false).
				Page(20, 0).
				Build(ctx, dialect)
			if err != nil {
				t.Fatalf("BuildSelect: %v", err)
			}
			if selSQL != tc.wantSelect {
				t.Fatalf("select mismatch:\ngot:  %s\nwant: %s", selSQL, tc.wantSelect)
			}
			if len(selArgs) != 5 {
				t.Fatalf("unexpected select args: %#v", selArgs)
			}

			insSQL, insArgs, err := meta.BuildInsertIgnore(ctx, dialect, []ColumnValue{
				{Column: "id", Value: "b-1"},
				{Column: "title", Value: "Go"},
				{Column: "version", Value: domain.InitialVersion},
			})
			if err != nil {
				t.Fatalf("BuildInsertIgnore: %v", err)
			}
			if insSQL != tc.wantInsIgn {
				t.Fatalf("insert-ignore mismatch:\ngot:  %s\nwant: %s", insSQL, tc.wantInsIgn)
			}
			if len(insArgs) != 6 || insArgs[0] != "t-1" || insArgs[5] != int64(1) {
				t.Fatalf("unexpected insert args: %#v", insArgs)
			}
		})
	}

	// Disabling typed domain.SoftDeleteEntity omits deleted_at IS NULL while keeping Owner.
	noSoftDelCtx, err := datafilter.WithDisabled[domain.SoftDeleteEntity](ctx)
	if err != nil {
		t.Fatalf("WithDisabled: %v", err)
	}
	noSoftDelSQL, _, err := meta.Select("id").Build(noSoftDelCtx, PostgresDialect)
	if err != nil {
		t.Fatalf("Select without SoftDelete: %v", err)
	}
	if strings.Contains(noSoftDelSQL, "deleted_at") {
		t.Fatalf("SoftDelete should be omitted when disabled: %s", noSoftDelSQL)
	}
	if !strings.Contains(noSoftDelSQL, `"b"."tenant_id" = $1`) {
		t.Fatalf("Owner predicate must still be enforced: %s", noSoftDelSQL)
	}
}

func TestQuerySpecFailClosedAndUniqueViolationClassification(t *testing.T) {
	spec := QuerySpec{Table: "books", Columns: []string{"id"}}
	if _, _, err := spec.BuildSelect(context.Background(), PostgresDialect); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied without binding, got %v", err)
	}

	ctx := trustedContext(t, "t-1")
	badSort := spec
	badSort.AllowedSorts = map[string]string{"title": "title"}
	badSort.Sorts = []SortField{{Field: "title; DROP TABLE books"}}
	if _, _, err := badSort.BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrDisallowedSort) {
		t.Fatalf("expected ErrDisallowedSort, got %v", err)
	}

	if _, _, err := spec.BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "title", Value: "X"}}, "version", 0); !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("expected domain.ErrInvalidVersion for expected=0, got %v", err)
	}

	for _, err := range []error{
		ErrUniqueViolation,
		errors.New("ERROR: duplicate key value violates unique constraint \"books_pkey\" (SQLSTATE 23505)"),
		errors.New("Error 1062 (23000): Duplicate entry 'general' for key 'PRIMARY'"),
		errors.New("constraint failed: UNIQUE constraint failed: categories.code (2067)"),
	} {
		if !IsUniqueViolation(err) {
			t.Fatalf("expected IsUniqueViolation=true for %v", err)
		}
	}
	if IsUniqueViolation(errors.New("connection refused")) {
		t.Fatalf("unrelated error must not match IsUniqueViolation")
	}
}
