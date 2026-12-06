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

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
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

func (a Authority) Check(ctx context.Context, p scope.PrincipalRef, tenant string) (string, error) {
	if ctx == nil || a.DB == nil || tenant == "" || p.ID == "" || (p.Kind != "user" && p.Kind != "service") {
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
	rows, err := a.DB.QueryContext(ctx, query, tenant, p.Kind, p.ID)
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
