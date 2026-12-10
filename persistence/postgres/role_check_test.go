package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestValidateAppRoleGuards(t *testing.T) {
	ctx := context.Background()

	var nilRes *Resource
	if err := nilRes.ValidateAppRole(ctx); !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("nil Resource expected ErrUnsafeRole, got %v", err)
	}
	if err := ValidateAppRole(nil, nil); !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("nil ctx/pool expected ErrUnsafeRole, got %v", err)
	}

	safeHandler := func(sqlStr string) fakePGResult {
		switch {
		case strings.Contains(sqlStr, "pg_has_role(current_user, oid, 'MEMBER')"):
			return fakePGResult{
				cols:    []string{"rolname", "rolsuper", "rolbypassrls"},
				colOIDs: []uint32{25, 16, 16},
				rows:    nil,
				tag:     "SELECT 0",
			}
		case strings.Contains(sqlStr, "FROM pg_roles"):
			return fakePGResult{
				cols:    []string{"rolname", "rolsuper", "rolbypassrls"},
				colOIDs: []uint32{25, 16, 16},
				rows:    [][]string{{"pangolin_app", "f", "f"}},
				tag:     "SELECT 1",
			}
		case strings.Contains(sqlStr, "FROM unnest("):
			return fakePGResult{
				cols:    []string{"s"},
				colOIDs: []uint32{25},
				rows:    nil,
				tag:     "SELECT 0",
			}
		case strings.Contains(sqlStr, "relforcerowsecurity"):
			return fakePGResult{
				cols:    []string{"owns", "relrowsecurity", "relforcerowsecurity"},
				colOIDs: []uint32{16, 16, 16},
				rows:    [][]string{{"f", "t", "t"}},
				tag:     "SELECT 1",
			}
		default:
			return fakePGResult{
				cols:    []string{"nspname", "relname"},
				colOIDs: []uint32{25, 25},
				rows:    nil,
				tag:     "SELECT 0",
			}
		}
	}

	t.Run("safe least-privilege role passes default and explicit checks", func(t *testing.T) {
		pool, _ := newFakePGPool(t, safeHandler)
		res := &Resource{Pool: pool}
		if err := res.ValidateAppRole(ctx); err != nil {
			t.Fatalf("expected safe role to pass: %v", err)
		}
		if err := res.ValidateAppRole(ctx,
			nil,
			WithOwnedSchemas("pangolin_books"),
			WithForceRLSTables(TableRef{Schema: "pangolin_books", Table: "books"}),
		); err != nil {
			t.Fatalf("expected safe role with schema and force-RLS checks to pass: %v", err)
		}
	})

	t.Run("rejects empty schema or invalid table reference", func(t *testing.T) {
		pool, _ := newFakePGPool(t, safeHandler)
		if err := ValidateAppRole(ctx, pool, WithOwnedSchemas("  ")); !errors.Is(err, ErrUnsafeRole) {
			t.Fatalf("empty schema expected ErrUnsafeRole, got %v", err)
		}
		if err := ValidateAppRole(ctx, pool, WithForceRLSTables(TableRef{Schema: "public", Table: ""})); !errors.Is(err, ErrUnsafeRole) {
			t.Fatalf("empty table expected ErrUnsafeRole, got %v", err)
		}
	})

	t.Run("rejects SUPERUSER role", func(t *testing.T) {
		pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
			return fakePGResult{
				cols:    []string{"rolname", "rolsuper", "rolbypassrls"},
				colOIDs: []uint32{25, 16, 16},
				rows:    [][]string{{"postgres", "t", "f"}},
				tag:     "SELECT 1",
			}
		})
		err := ValidateAppRole(ctx, pool)
		if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), "SUPERUSER") {
			t.Fatalf("expected SUPERUSER ErrUnsafeRole, got %v", err)
		}
	})

	t.Run("rejects BYPASSRLS role", func(t *testing.T) {
		pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
			return fakePGResult{
				cols:    []string{"rolname", "rolsuper", "rolbypassrls"},
				colOIDs: []uint32{25, 16, 16},
				rows:    [][]string{{"pangolin_admin", "f", "t"}},
				tag:     "SELECT 1",
			}
		})
		err := ValidateAppRole(ctx, pool)
		if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), "BYPASSRLS") {
			t.Fatalf("expected BYPASSRLS ErrUnsafeRole, got %v", err)
		}
	})

	t.Run("rejects MEMBER of privileged SUPERUSER or BYPASSRLS role (NOINHERIT/SET ROLE)", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			row     []string
			wantSub string
		}{
			{name: "member of superuser", row: []string{"pg_super_grp", "t", "f"}, wantSub: "member of SUPERUSER role"},
			{name: "member of bypassrls", row: []string{"pg_bypass_grp", "f", "t"}, wantSub: "member of BYPASSRLS role"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
					if strings.Contains(sqlStr, "pg_has_role(current_user, oid, 'MEMBER')") {
						return fakePGResult{
							cols:    []string{"rolname", "rolsuper", "rolbypassrls"},
							colOIDs: []uint32{25, 16, 16},
							rows:    [][]string{tc.row},
							tag:     "SELECT 1",
						}
					}
					return safeHandler(sqlStr)
				})
				err := ValidateAppRole(ctx, pool)
				if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("got %v, want ErrUnsafeRole containing %q", err, tc.wantSub)
				}
			})
		}
	})

	t.Run("rejects nonexistent or misspelled schema in WithOwnedSchemas", func(t *testing.T) {
		pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
			if strings.Contains(sqlStr, "FROM unnest(") {
				return fakePGResult{
					cols:    []string{"s"},
					colOIDs: []uint32{25},
					rows:    [][]string{{"pangolin_typoo"}},
					tag:     "SELECT 1",
				}
			}
			return safeHandler(sqlStr)
		})
		err := ValidateAppRole(ctx, pool, WithOwnedSchemas("pangolin_typoo"))
		if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), "not found in pg_namespace") {
			t.Fatalf("expected missing schema ErrUnsafeRole, got %v", err)
		}
	})

	t.Run("rejects table owner role", func(t *testing.T) {
		pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
			if strings.Contains(sqlStr, "FROM pg_class") && !strings.Contains(sqlStr, "relforcerowsecurity") {
				if !strings.Contains(sqlStr, "pg_has_role(current_user, c.relowner, 'MEMBER')") {
					t.Errorf("ownership query must use MEMBER check, got: %s", sqlStr)
				}
				return fakePGResult{
					cols:    []string{"nspname", "relname"},
					colOIDs: []uint32{25, 25},
					rows:    [][]string{{"pangolin_books", "books"}},
					tag:     "SELECT 1",
				}
			}
			return safeHandler(sqlStr)
		})
		err := ValidateAppRole(ctx, pool)
		if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), "pangolin_books.books") {
			t.Fatalf("expected table owner ErrUnsafeRole, got %v", err)
		}
	})

	t.Run("rejects missing, owned, or non-FORCE-RLS explicit tables", func(t *testing.T) {
		cases := []struct {
			name    string
			rlsRes  fakePGResult
			wantSub string
		}{
			{
				name:    "missing table",
				rlsRes:  fakePGResult{cols: []string{"owns", "rls", "force"}, colOIDs: []uint32{16, 16, 16}, rows: nil, tag: "SELECT 0"},
				wantSub: "not found",
			},
			{
				name:    "owned explicit table",
				rlsRes:  fakePGResult{cols: []string{"owns", "rls", "force"}, colOIDs: []uint32{16, 16, 16}, rows: [][]string{{"t", "t", "t"}}, tag: "SELECT 1"},
				wantSub: "owns table",
			},
			{
				name:    "missing force RLS",
				rlsRes:  fakePGResult{cols: []string{"owns", "rls", "force"}, colOIDs: []uint32{16, 16, 16}, rows: [][]string{{"f", "t", "f"}}, tag: "SELECT 1"},
				wantSub: "FORCE ROW LEVEL SECURITY",
			},
			{
				name:    "RLS disabled",
				rlsRes:  fakePGResult{cols: []string{"owns", "rls", "force"}, colOIDs: []uint32{16, 16, 16}, rows: [][]string{{"f", "f", "f"}}, tag: "SELECT 1"},
				wantSub: "FORCE ROW LEVEL SECURITY",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
					if strings.Contains(sqlStr, "relforcerowsecurity") {
						return tc.rlsRes
					}
					return safeHandler(sqlStr)
				})
				err := ValidateAppRole(ctx, pool, WithForceRLSTables(TableRef{Schema: "app", Table: "orders"}))
				if !errors.Is(err, ErrUnsafeRole) || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("got %v, want ErrUnsafeRole containing %q", err, tc.wantSub)
				}
			})
		}
	})

	t.Run("propagates database errors fail-closed", func(t *testing.T) {
		pgErr := &pgconn.PgError{Code: "42501", Message: "permission denied"}
		for _, stage := range []string{"pg_roles", "priv_member", "schemas", "ownership", "rls"} {
			t.Run(stage, func(t *testing.T) {
				pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
					switch stage {
					case "pg_roles":
						if strings.Contains(sqlStr, "FROM pg_roles") && !strings.Contains(sqlStr, "pg_has_role") {
							return fakePGResult{pgErr: pgErr}
						}
					case "priv_member":
						if strings.Contains(sqlStr, "pg_has_role(current_user, oid, 'MEMBER')") {
							return fakePGResult{pgErr: pgErr}
						}
					case "schemas":
						if strings.Contains(sqlStr, "FROM unnest(") {
							return fakePGResult{pgErr: pgErr}
						}
					case "ownership":
						if strings.Contains(sqlStr, "pg_class") && !strings.Contains(sqlStr, "relforcerowsecurity") {
							return fakePGResult{pgErr: pgErr}
						}
					case "rls":
						if strings.Contains(sqlStr, "relforcerowsecurity") {
							return fakePGResult{pgErr: pgErr}
						}
					}
					return safeHandler(sqlStr)
				})
				err := ValidateAppRole(ctx, pool, WithOwnedSchemas("app"), WithForceRLSTables(TableRef{Schema: "app", Table: "orders"}))
				if err == nil || errors.Is(err, ErrUnsafeRole) {
					t.Fatalf("stage %s expected driver error, got %v", stage, err)
				}
			})
		}
	})
}
