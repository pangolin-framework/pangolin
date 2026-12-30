package database

import (
	"errors"
	"strings"
	"testing"
)

func TestWhereBuilderCombinatorsAndLike(t *testing.T) {
	ctx := trustedContext(t, "t-1")

	t.Run("postgres", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "u")
		wb.ApplyOwner(ctx, OwnerModeTenantOnly).
			And(func(a *WhereBuilder) {
				a.Eq("active", true)
			}).
			Or(
				func(b *WhereBuilder) { b.Eq("tier", "gold"); b.Gt("score", 10) },
				func(b *WhereBuilder) { b.Like("name", `%a\_b%`) },
			).
			Not(func(n *WhereBuilder) {
				n.Eq("blocked", true)
			}).
			Or().
			And(func(*WhereBuilder) {}).
			Not(func(*WhereBuilder) {}).
			AlwaysTrue()

		sqlText, args, err := wb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		want := `"u"."tenant_id" = $1 AND ("u"."active" = $2) AND (("u"."tier" = $3 AND "u"."score" > $4) OR ("u"."name" LIKE $5)) AND NOT ("u"."blocked" = $6) AND 1 = 0 AND 1 = 1`
		if sqlText != want {
			t.Fatalf("sql mismatch:\ngot:  %s\nwant: %s", sqlText, want)
		}
		if len(args) != 6 || args[0] != "t-1" || args[4] != `%a\_b%` {
			t.Fatalf("unexpected args: %#v", args)
		}
	})

	t.Run("mysql_bound_pattern", func(t *testing.T) {
		wb := NewWhereBuilder(MySQLDialect, "")
		wb.Like("name", `foo\%bar`).AlwaysFalse()
		sqlText, args, err := wb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !strings.Contains(sqlText, `LIKE ?`) || !strings.HasSuffix(sqlText, "1 = 0") {
			t.Fatalf("mysql sql = %s", sqlText)
		}
		if len(args) != 1 || args[0] != `foo\%bar` {
			t.Fatalf("unexpected args: %#v", args)
		}
	})

	t.Run("or_propagates_sub_error", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "")
		wb.Or(func(b *WhereBuilder) { b.Eq("", "bad") })
		if _, _, err := wb.Build(); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("err = %v, want ErrInvalidQuerySpec", err)
		}
	})
}

func TestWhereBuilderNotEmptyAndNilFailClosed(t *testing.T) {
	ctx := trustedContext(t, "t-1")

	t.Run("empty_not_fails_closed", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "t")
		wb.ApplyOwner(ctx, OwnerModeTenantOnly).Not(func(*WhereBuilder) {})
		sqlText, args, err := wb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		want := `"t"."tenant_id" = $1 AND 1 = 0`
		if sqlText != want || len(args) != 1 || args[0] != "t-1" {
			t.Fatalf("got (%q, %#v), want (%q, [t-1])", sqlText, args, want)
		}
	})

	t.Run("nil_not_fails_closed", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "t")
		wb.ApplyOwner(ctx, OwnerModeTenantOnly).Not(nil)
		sqlText, args, err := wb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		want := `"t"."tenant_id" = $1 AND 1 = 0`
		if sqlText != want || len(args) != 1 || args[0] != "t-1" {
			t.Fatalf("got (%q, %#v), want (%q, [t-1])", sqlText, args, want)
		}
	})

	t.Run("not_propagates_sub_error", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "t")
		wb.Not(func(n *WhereBuilder) { n.Eq("", "bad") })
		if _, _, err := wb.Build(); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("err = %v, want ErrInvalidQuerySpec", err)
		}
	})
}
