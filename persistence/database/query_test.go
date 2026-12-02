package database

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
		driver     string
		wantEngine Engine
		wantSelect string
		wantInsIgn string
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

type plainEntity struct {
	ID string
}

type activeOnlyFilter struct{}

type sqlStateErr string

func (e sqlStateErr) Error() string    { return string(e) }
func (e sqlStateErr) SQLState() string { return string(e) }

func TestDialectHelpersAndParsing(t *testing.T) {
	// Effective normalization.
	if (Dialect{}).Effective().Engine != EnginePostgres {
		t.Fatalf("zero Dialect should default to Postgres")
	}
	if (Dialect{Engine: EngineMySQL}).Effective().Engine != EngineMySQL {
		t.Fatalf("partial MySQL Dialect should resolve to MySQLDialect")
	}
	if (Dialect{Engine: Engine("unknown")}).Effective().Engine != EnginePostgres {
		t.Fatalf("unknown partial Dialect should fall back to PostgresDialect")
	}

	// Table & InsertIgnoreSQL across all 3 engines.
	if got := PostgresDialect.Table("", "books"); got != `"books"` {
		t.Fatalf("Table empty schema: %q", got)
	}
	if got := PostgresDialect.Table("pangolin", "books"); got != `"pangolin"."books"` {
		t.Fatalf("PG Table: %q", got)
	}
	if got := MySQLDialect.Table("pangolin", "books"); got != "`pangolin_books`" {
		t.Fatalf("MySQL Table: %q", got)
	}
	for _, d := range []Dialect{PostgresDialect, MySQLDialect, SQLiteDialect} {
		q := d.InsertIgnoreSQL(d.Table("s", "t"), []string{"a", "b"})
		if q == "" {
			t.Fatalf("InsertIgnoreSQL empty for %s", d.Engine)
		}
	}

	// ParseTimestamp across time.Time, []byte, string layouts, invalid string, unsupported type.
	now := time.Now().UTC().Truncate(time.Second)
	if ts, err := ParseTimestamp(now); err != nil || !ts.Equal(now) {
		t.Fatalf("ParseTimestamp(time.Time): %v %v", ts, err)
	}
	if ts, err := ParseTimestamp([]byte("2026-01-02 03:04:05")); err != nil || ts.Year() != 2026 {
		t.Fatalf("ParseTimestamp([]byte): %v %v", ts, err)
	}
	if ts, err := ParseTimestamp("2026-01-02T03:04:05Z"); err != nil || ts.Year() != 2026 {
		t.Fatalf("ParseTimestamp(string): %v %v", ts, err)
	}
	if _, err := ParseTimestamp("not-a-timestamp"); err == nil {
		t.Fatalf("expected error for invalid timestamp string")
	}
	if _, err := ParseTimestamp(12345); err == nil {
		t.Fatalf("expected error for unsupported timestamp type")
	}

	// ParseBool across bool, int64, uint64, []byte, string, invalid type.
	for _, tc := range []struct {
		in   any
		want bool
	}{
		{true, true},
		{false, false},
		{int64(1), true},
		{int64(0), false},
		{uint64(1), true},
		{[]byte("true"), true},
		{[]byte("0"), false},
		{"t", true},
		{"false", false},
	} {
		got, err := ParseBool(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseBool(%#v) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseBool(3.14); err == nil {
		t.Fatalf("expected error for unsupported bool type")
	}

	// DialectForEngine / DialectFromConfig error paths.
	if _, err := DialectForEngine("oracle"); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("DialectForEngine oracle: %v", err)
	}
	if _, err := DialectFromConfig(nil, ""); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("DialectFromConfig nil: %v", err)
	}
	emptyReader, _ := config.NewLoader(nil).Load(nil)
	if _, err := DialectFromConfig(emptyReader, ""); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("DialectFromConfig missing key: %v", err)
	}

	// IsUniqueViolation nil & SQLState().
	if IsUniqueViolation(nil) {
		t.Fatalf("IsUniqueViolation(nil) must be false")
	}
	if !IsUniqueViolation(sqlStateErr("23505")) {
		t.Fatalf("IsUniqueViolation SQLState 23505 must be true")
	}
}

func TestEntityMetaAndWhereBuilderComprehensive(t *testing.T) {
	// MustEntityMeta panic on invalid config.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatalf("expected panic from MustEntityMeta with empty table")
			}
		}()
		_ = MustEntityMeta[plainEntity](EntityConfig{})
	}()

	// Value-type struct (non-pointer T) still auto-detects pointer-receiver mixins.
	valMeta := MustEntityMeta[testBookEntity](EntityConfig{
		Table:        "books",
		Alias:        "b",
		OwnerMode:    OwnerModeScopeAware,
		AllowedSorts: map[string]string{"title": "title"},
		MaxLimit:     25,
		Filters: []FilterPredicate{
			TypedFilter[activeOnlyFilter]("active", "=", true),
			{Column: "archived_at", Op: "IS NULL"},
			{Column: "published_at", Op: "IS NOT NULL"},
		},
	})
	if valMeta.Table() != "books" || !valMeta.IsSoftDeletable() || !valMeta.IsVersioned() {
		t.Fatalf("value-type EntityMeta detection failed")
	}

	ctx := trustedContext(t, "t-1")

	// Chained Where + all comparison operators + DESC sort + Offset + Count.
	selSQL, selArgs, err := valMeta.Select("id", "title").
		Where(func(w *WhereBuilder) {
			w.Eq("a", 1).Neq("b", 2).Gt("c", 3).Gte("d", 4).Lt("e", 5).Lte("f", 6).Like("g", "%x%").In("h", "x", "y").In("empty_in")
		}).
		Where(func(w *WhereBuilder) {
			w.IsNotNull("k")
		}).
		OrderBy("title", true).
		Page(0, 10).
		Build(ctx, PostgresDialect)
	if err != nil {
		t.Fatalf("chained BuildSelect: %v", err)
	}
	for _, want := range []string{"<>", ">", ">=", "<", "<=", "LIKE", "IN (", "1 = 0", "IS NOT NULL", "DESC", "LIMIT", "OFFSET"} {
		if !strings.Contains(selSQL, want) {
			t.Fatalf("expected %q in SQL: %s", want, selSQL)
		}
	}
	if len(selArgs) == 0 {
		t.Fatalf("expected non-empty args")
	}

	// Disabled typed filter is skipped.
	noActiveCtx, _ := datafilter.WithDisabled[activeOnlyFilter](ctx)
	cntSQL, _, err := valMeta.BuildCount(noActiveCtx, MySQLDialect, func(w *WhereBuilder) { w.Eq("status", "ok") })
	if err != nil || strings.Contains(cntSQL, "active") {
		t.Fatalf("BuildCount with disabled filter: sql=%s err=%v", cntSQL, err)
	}

	// BuildInsert (TenantOnly + ScopeAware) & BuildInsertIgnore error branches.
	tenantMeta := MustEntityMeta[plainEntity](EntityConfig{
		Table:     "tenants_items",
		OwnerMode: OwnerModeTenantOnly,
	})
	insSQL, insArgs, err := tenantMeta.BuildInsert(ctx, SQLiteDialect, []ColumnValue{{Column: "id", Value: "i1"}})
	if err != nil || !strings.Contains(insSQL, "INSERT INTO") || len(insArgs) != 2 {
		t.Fatalf("TenantOnly BuildInsert: sql=%s args=%v err=%v", insSQL, insArgs, err)
	}
	if _, _, err := tenantMeta.BuildInsert(ctx, Dialect{}, []ColumnValue{{Column: "id", Value: "i1"}}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildInsert bad dialect: %v", err)
	}
	if _, _, err := tenantMeta.BuildInsert(context.Background(), SQLiteDialect, []ColumnValue{{Column: "id", Value: "i1"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("BuildInsert missing owner: %v", err)
	}
	if _, _, err := tenantMeta.BuildInsert(ctx, SQLiteDialect, nil); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildInsert empty values: %v", err)
	}
	if _, _, err := tenantMeta.BuildInsert(ctx, SQLiteDialect, []ColumnValue{{Column: "", Value: 1}}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildInsert empty col: %v", err)
	}
	badModeMeta := MustEntityMeta[plainEntity](EntityConfig{Table: "x", OwnerMode: OwnerMode(99)})
	if _, _, err := badModeMeta.BuildInsert(ctx, SQLiteDialect, []ColumnValue{{Column: "id", Value: "1"}}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildInsert bad OwnerMode: %v", err)
	}
	badEngDialect := SQLiteDialect
	badEngDialect.Engine = Engine("oracle")
	if _, _, err := tenantMeta.BuildInsertIgnore(ctx, badEngDialect, []ColumnValue{{Column: "id", Value: "1"}}); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("BuildInsertIgnore bad engine: %v", err)
	}

	// BuildOptimisticUpdate & BuildSoftDelete (valid + error cases).
	updSQL, updArgs, err := valMeta.BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "title", Value: "New"}}, 3, func(w *WhereBuilder) {
		w.Eq("id", "b1")
	})
	if err != nil || !strings.Contains(updSQL, `"version" = "version" + 1`) || len(updArgs) == 0 {
		t.Fatalf("BuildOptimisticUpdate: sql=%s args=%v err=%v", updSQL, updArgs, err)
	}
	delSQL, delArgs, err := valMeta.BuildSoftDelete(ctx, PostgresDialect, time.Now().UTC(), "u1", 3, func(w *WhereBuilder) {
		w.Eq("id", "b1")
	})
	if err != nil || !strings.Contains(delSQL, `"deleted_at"`) || !strings.Contains(delSQL, `"deleted_by"`) || len(delArgs) == 0 {
		t.Fatalf("BuildSoftDelete: sql=%s args=%v err=%v", delSQL, delArgs, err)
	}
	if _, _, err := valMeta.BuildSoftDelete(ctx, PostgresDialect, time.Time{}, "u1", 3, nil); !errors.Is(err, domain.ErrInvalidTimestamp) {
		t.Fatalf("BuildSoftDelete zero time: %v", err)
	}
	if _, _, err := tenantMeta.BuildSoftDelete(ctx, PostgresDialect, time.Now().UTC(), "u1", 1, nil); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSoftDelete non-soft-deletable: %v", err)
	}

	// WhereBuilder & QuerySpec error guards.
	badWB := NewWhereBuilder(Dialect{}, "")
	if _, _, err := badWB.ApplyOwner(ctx, OwnerModeScopeAware).ApplyFilterPredicate(ctx, FilterPredicate{}).ExpectedVersion("v", 1).Eq("a", 1).In("b", 1).IsNull("c").IsNotNull("d").Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("bad WhereBuilder expected ErrInvalidQuerySpec, got %v", err)
	}
	wb := NewWhereBuilder(PostgresDialect, "")
	if sqlStr, _, err := wb.Build(); err != nil || sqlStr != "" {
		t.Fatalf("empty WhereBuilder: %q %v", sqlStr, err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").ApplyOwner(ctx, OwnerMode(99)).Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("ApplyOwner unknown mode: %v", err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").ApplyFilterPredicate(ctx, FilterPredicate{Column: "a", Op: "DROP"}).Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("ApplyFilterPredicate bad op: %v", err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").ExpectedVersion("v", 0).Build(); !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("ExpectedVersion 0: %v", err)
	}
	for _, fn := range []func(*WhereBuilder){
		func(w *WhereBuilder) { w.Eq("", 1) },
		func(w *WhereBuilder) { w.In("", 1) },
		func(w *WhereBuilder) { w.IsNull("") },
		func(w *WhereBuilder) { w.IsNotNull("") },
	} {
		w := NewWhereBuilder(PostgresDialect, "")
		fn(w)
		if _, _, err := w.Build(); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("empty column expected ErrInvalidQuerySpec, got %v", err)
		}
	}

	// QuerySpec BuildSelect / BuildCount / BuildOptimisticUpdate validation errors.
	if _, _, err := (QuerySpec{Table: "t", Columns: []string{"id"}}).BuildSelect(ctx, Dialect{}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect bad dialect: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect no columns: %v", err)
	}
	if _, _, err := (QuerySpec{Columns: []string{"id"}}).BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect no table: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t", Columns: []string{""}}).BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect empty column: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t", Columns: []string{"id"}, Limit: 999}).BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect bad limit: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t", Columns: []string{"id"}, Offset: -1}).BuildSelect(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildSelect negative offset: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildCount(ctx, Dialect{}); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildCount bad dialect: %v", err)
	}
	if _, _, err := (QuerySpec{}).BuildCount(ctx, PostgresDialect); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildCount empty table: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildOptimisticUpdate(ctx, Dialect{}, []ColumnValue{{Column: "a", Value: 1}}, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate bad dialect: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildOptimisticUpdate(ctx, PostgresDialect, nil, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate empty sets: %v", err)
	}
	if _, _, err := (QuerySpec{}).BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "a", Value: 1}}, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate empty table: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildOptimisticUpdate(ctx, PostgresDialect, []ColumnValue{{Column: "", Value: 1}}, "", 1); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("BuildOptimisticUpdate empty col: %v", err)
	}
	if _, _, err := (QuerySpec{Table: "t"}).BuildOptimisticUpdate(context.Background(), PostgresDialect, []ColumnValue{{Column: "a", Value: 1}}, "", 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("BuildOptimisticUpdate missing scope: %v", err)
	}
}
