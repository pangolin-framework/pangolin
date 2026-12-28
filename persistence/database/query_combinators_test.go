package database

import (
	"errors"
	"strings"
	"testing"
)

func TestWhereBuilderCombinatorsAndLikeEscape(t *testing.T) {
	ctx := trustedContext(t, "t-1")

	t.Run("postgres", func(t *testing.T) {
		wb := NewWhereBuilder(PostgresDialect, "u")
		wb.ApplyOwner(ctx, OwnerModeTenantOnly).
			And(func(a *WhereBuilder) {
				a.Eq("active", true)
			}).
			Or(
				func(b *WhereBuilder) { b.Eq("tier", "gold"); b.Gt("score", 10) },
				func(b *WhereBuilder) { b.LikeEscape("name", `%a\_b%`, `\`) },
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
		want := `"u"."tenant_id" = $1 AND ("u"."active" = $2) AND (("u"."tier" = $3 AND "u"."score" > $4) OR ("u"."name" LIKE $5 ESCAPE '\')) AND NOT ("u"."blocked" = $6) AND 1 = 1`
		if sqlText != want {
			t.Fatalf("sql mismatch:\ngot:  %s\nwant: %s", sqlText, want)
		}
		if len(args) != 6 || args[0] != "t-1" || args[4] != `%a\_b%` {
			t.Fatalf("unexpected args: %#v", args)
		}
	})

	t.Run("mysql_backslash_escape", func(t *testing.T) {
		wb := NewWhereBuilder(MySQLDialect, "")
		wb.LikeEscape("name", `foo\%bar`, `\`).AlwaysFalse()
		sqlText, args, err := wb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !strings.Contains(sqlText, `LIKE ? ESCAPE '\\'`) || !strings.HasSuffix(sqlText, "1 = 0") {
			t.Fatalf("mysql sql = %s", sqlText)
		}
		if len(args) != 1 || args[0] != `foo\%bar` {
			t.Fatalf("unexpected args: %#v", args)
		}
	})

	t.Run("invalid_escape", func(t *testing.T) {
		wb := NewWhereBuilder(SQLiteDialect, "")
		wb.LikeEscape("name", "%x%", "ab")
		if _, _, err := wb.Build(); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("err = %v, want ErrInvalidQuerySpec", err)
		}
		wb2 := NewWhereBuilder(SQLiteDialect, "")
		wb2.LikeEscape("name", "%x%", "'")
		if _, _, err := wb2.Build(); !errors.Is(err, ErrInvalidQuerySpec) {
			t.Fatalf("quote escape err = %v, want ErrInvalidQuerySpec", err)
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
