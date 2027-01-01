package database

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	_ "modernc.org/sqlite"
)

type keysetTestItem struct {
	domain.SoftDeletable
	ID        string
	CreatedAt time.Time
}

func TestQuerySpecMaxOffsetAndKeysetGuardFailClosed(t *testing.T) {
	ctx := trustedContext(t, "t1")
	ts := time.Date(2027, 1, 1, 12, 0, 0, 123456789, time.FixedZone("UTC+8", 8*3600))

	meta := MustEntityMeta[keysetTestItem](EntityConfig{
		Table:        "items",
		Alias:        "i",
		AllowedSorts: map[string]string{"created_at": "created_at", "id": "id"},
		MaxLimit:     20,
		MaxOffset:    50,
	})

	// Multi-engine SQL rendering and placeholder numbering.
	for _, tc := range []struct {
		name      string
		dialect   Dialect
		wantStart string
		wantTime  any
	}{
		{"postgres", PostgresDialect, `("i"."tenant_id" = $1 AND "i"."scope_kind" = $2`, ts.UTC()},
		{"mysql", MySQLDialect, "(`i`.`tenant_id` = ? AND `i`.`scope_kind` = ?", ts.UTC()},
		{"sqlite", SQLiteDialect, "(`i`.`tenant_id` = ? AND `i`.`scope_kind` = ?", ts.UTC().Format(sqliteTimeLayout)},
	} {
		sqlText, args, err := meta.Select("id", "created_at").
			OrderBy("created_at", true).
			OrderBy("id", false).
			After(
				KeysetBound{Field: "created_at", Desc: true, Value: ts},
				KeysetBound{Field: "id", Desc: false, Value: "row-2"},
			).
			Page(5, 0).
			Build(ctx, tc.dialect)
		if err != nil {
			t.Fatalf("%s Build: %v", tc.name, err)
		}
		if !strings.Contains(sqlText, "< ") || !strings.Contains(sqlText, " OR ") || !strings.Contains(sqlText, "> ") {
			t.Fatalf("%s unexpected keyset SQL: %s", tc.name, sqlText)
		}
		if strings.Contains(sqlText, "OFFSET") {
			t.Fatalf("%s keyset SQL must not emit OFFSET: %s", tc.name, sqlText)
		}
		if args[4] != tc.wantTime {
			t.Fatalf("%s time arg mismatch: got %#v want %#v", tc.name, args[4], tc.wantTime)
		}
		_ = tc.wantStart
		if tc.dialect.Engine == EnginePostgres {
			if !strings.Contains(sqlText, `$1`) || !strings.Contains(sqlText, `$6`) || !strings.Contains(sqlText, `$7`) || len(args) != 7 {
				t.Fatalf("postgres placeholder numbering mismatch (len=%d): %s", len(args), sqlText)
			}
		}
	}

	// BuildCount ignores keyset bounds.
	countSQL, countArgs, err := (QuerySpec{
		Table:        "items",
		Columns:      []string{"id"},
		AllowedSorts: map[string]string{"id": "id"},
		Sorts:        []SortField{{Field: "id"}},
		KeysetAfter:  []KeysetBound{{Field: "id", Value: "a"}},
	}).BuildCount(ctx, PostgresDialect)
	if err != nil || strings.Contains(countSQL, ">") || len(countArgs) != 3 {
		t.Fatalf("BuildCount should ignore KeysetAfter: sql=%s args=%v err=%v", countSQL, countArgs, err)
	}

	// After() clears when called empty.
	sel := meta.Select("id").OrderBy("id", false).After(KeysetBound{Field: "id", Value: "a"}).After()
	if selSQL, _, err := sel.Build(ctx, PostgresDialect); err != nil || strings.Contains(selSQL, ">") {
		t.Fatalf("After() should clear bounds: sql=%s err=%v", selSQL, err)
	}

	// Fail-closed validation matrix.
	for name, spec := range map[string]QuerySpec{
		"negative max offset": {Table: "items", Columns: []string{"id"}, MaxOffset: -1},
		"offset > max offset": {Table: "items", Columns: []string{"id"}, MaxOffset: 10, Offset: 11},
		"offset > default":    {Table: "items", Columns: []string{"id"}, Offset: DefaultMaxOffset + 1},
		"keyset + offset": {
			Table:        "items",
			Columns:      []string{"id"},
			AllowedSorts: map[string]string{"id": "id"},
			Sorts:        []SortField{{Field: "id"}},
			KeysetAfter:  []KeysetBound{{Field: "id", Value: "a"}},
			Offset:       1,
		},
		"keyset > sorts": {
			Table:        "items",
			Columns:      []string{"id"},
			AllowedSorts: map[string]string{"id": "id"},
			KeysetAfter:  []KeysetBound{{Field: "id", Value: "a"}},
		},
		"keyset disallowed field": {
			Table:        "items",
			Columns:      []string{"id"},
			AllowedSorts: map[string]string{"id": "id"},
			Sorts:        []SortField{{Field: "id"}},
			KeysetAfter:  []KeysetBound{{Field: "secret", Value: "a"}},
		},
		"keyset dir mismatch": {
			Table:        "items",
			Columns:      []string{"id"},
			AllowedSorts: map[string]string{"id": "id"},
			Sorts:        []SortField{{Field: "id", Desc: true}},
			KeysetAfter:  []KeysetBound{{Field: "id", Desc: false, Value: "a"}},
		},
		"keyset nil value": {
			Table:        "items",
			Columns:      []string{"id"},
			AllowedSorts: map[string]string{"id": "id"},
			Sorts:        []SortField{{Field: "id"}},
			KeysetAfter:  []KeysetBound{{Field: "id", Value: nil}},
		},
	} {
		if _, _, err := spec.BuildSelect(ctx, PostgresDialect); err == nil {
			t.Fatalf("case %s: expected error", name)
		} else if name == "keyset disallowed field" {
			if !errors.Is(err, ErrDisallowedSort) {
				t.Fatalf("case %s: want ErrDisallowedSort, got %v", name, err)
			}
		} else if !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("case %s: want ErrInvalidQuerySpec, got %v", name, err)
		}
	}

	// Direct WhereBuilder.KeysetAfter guards.
	if _, _, err := NewWhereBuilder(PostgresDialect, "").KeysetAfter().Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("empty KeysetAfter should fail: %v", err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").KeysetAfter(KeysetBound{Field: " ", Value: "x"}).Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("blank column KeysetAfter should fail: %v", err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").KeysetAfter(KeysetBound{Field: "id", Value: nil}).Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("nil value KeysetAfter should fail: %v", err)
	}
	if _, _, err := NewWhereBuilder(PostgresDialect, "").KeysetAfter().KeysetAfter(KeysetBound{Field: "id", Value: "x"}).Build(); !errors.Is(err, ErrInvalidQuerySpec) {
		t.Fatalf("prior error should propagate through KeysetAfter: %v", err)
	}
}

func TestEntityMetaKeysetPaginationSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "keyset.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE items (
			tenant_id TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			deleted_at TEXT,
			PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
		)
	`)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	rowsData := []struct {
		tenant, id string
		at         time.Time
		deleted    *string
	}{
		{"t1", "a", t0.Add(time.Minute), nil},
		{"t1", "b", t0.Add(time.Minute), nil},
		{"t1", "c", t0.Add(time.Minute), nil},
		{"t1", "d", t0.Add(2 * time.Minute), nil},
		{"t1", "e", t0.Add(3 * time.Minute), ptrStr("2027-01-01T11:00:00.000000000Z")},
		{"t2", "x", t0.Add(4 * time.Minute), nil},
	}
	for _, r := range rowsData {
		_, err := db.Exec(
			`INSERT INTO items(tenant_id, scope_kind, scope_id, id, created_at, deleted_at) VALUES(?,?,?,?,?,?)`,
			r.tenant, "tenant", r.tenant, r.id, TimestampParam(SQLiteDialect, r.at), r.deleted,
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	ctx := trustedContext(t, "t1")
	meta := MustEntityMeta[keysetTestItem](EntityConfig{
		Table:        "items",
		Alias:        "i",
		AllowedSorts: map[string]string{"created_at": "created_at", "id": "id"},
	})

	// Traverse in pages of 2; expected live order for t1: d, a, b, c.
	var got []string
	var lastAt time.Time
	var lastID string
	for page := range 5 {
		sel := meta.Select("id", "created_at").OrderBy("created_at", true).OrderBy("id", false).Page(2, 0)
		if page > 0 {
			sel.After(
				KeysetBound{Field: "created_at", Desc: true, Value: lastAt},
				KeysetBound{Field: "id", Desc: false, Value: lastID},
			)
		}
		q, args, err := sel.Build(ctx, SQLiteDialect)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var id string
			var rawAt any
			if err := rows.Scan(&id, &rawAt); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			parsed, err := ParseTimestamp(rawAt)
			if err != nil {
				rows.Close()
				t.Fatal(err)
			}
			got = append(got, id)
			lastAt, lastID = parsed, id
			n++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if n < 2 {
			break
		}
	}
	want := []string{"d", "a", "b", "c"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("keyset traversal mismatch: got %v want %v", got, want)
	}
}

func ptrStr(s string) *string { return &s }
