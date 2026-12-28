// Package database implements the driver-neutral authoritative tenant projection
// across PostgreSQL, MySQL, and SQLite.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/internal/readsnapshot"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the tenant membership projection SQL migrations rooted
// directly at the SQL files for engine (PostgreSQL, MySQL, or SQLite).
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Authority owns no pool: composition closes its injected infrastructure *sql.DB.
// Its only operation is a restricted tenant-membership projection query.
type Authority struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

type membershipRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdMembershipRows struct{ *sql.Rows }

func (r stdMembershipRows) Close() { _ = r.Rows.Close() }

func (a Authority) Check(ctx context.Context, p scope.PrincipalRef, tenant string) (string, error) {
	if ctx == nil || a.DB == nil || tenant == "" || strings.TrimSpace(tenant) != tenant || p.ID == "" || strings.TrimSpace(p.ID) != p.ID || (p.Kind != "user" && p.Kind != "service") {
		return "", scope.ErrDenied
	}
	d := a.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, principal_kind, principal_id, state, revision FROM %s WHERE tenant_id=%s AND principal_kind=%s AND principal_id=%s AND state='active'",
		d.Table("pangolin_security", "tenant_memberships"),
		d.Placeholder(1),
		d.Placeholder(2),
		d.Placeholder(3),
	)
	var (
		rows membershipRows
		err  error
	)
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == tenant {
		if ex, uowErr := dbport.Current(ctx); uowErr == nil {
			rows, err = ex.Query(ctx, query, tenant, p.Kind, p.ID)
		} else if !errors.Is(uowErr, uow.ErrRequired) {
			return "", errors.Join(scope.ErrAuthorityUnavailable, uowErr)
		}
	}
	if rows == nil && err == nil {
		if snapTx, ok := readsnapshot.Lookup(ctx, a.DB, tenant); ok {
			var stdRows *sql.Rows
			stdRows, err = snapTx.QueryContext(ctx, query, tenant, p.Kind, p.ID)
			if err == nil {
				rows = stdMembershipRows{Rows: stdRows}
			}
		}
	}
	if rows == nil && err == nil {
		var stdRows *sql.Rows
		stdRows, err = a.DB.QueryContext(ctx, query, tenant, p.Kind, p.ID)
		if err == nil {
			rows = stdMembershipRows{Rows: stdRows}
		}
	}
	if err != nil {
		return "", errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			gotTenant, gotKind, gotID, gotState string
			revision                            int64
		)
		if err := rows.Scan(&gotTenant, &gotKind, &gotID, &gotState, &revision); err != nil {
			return "", errors.Join(scope.ErrAuthorityUnavailable, err)
		}
		if gotTenant != tenant || gotKind != p.Kind || gotID != p.ID || gotState != "active" {
			continue
		}
		if revision <= 0 {
			return "", scope.ErrAuthorityUnavailable
		}
		return strconv.FormatInt(revision, 10), nil
	}
	if err := rows.Err(); err != nil {
		return "", errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	return "", scope.ErrDenied
}
