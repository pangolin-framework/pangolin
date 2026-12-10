// Package postgres implements the local authoritative tenant projection.
package postgres

import (
	"context"
	"embed"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pgexec "github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations/*.sql
var Migrations embed.FS

// Authority owns no pool: composition closes its injected infrastructure pool.
// Its only operation is a restricted tenant-membership projection query.
type Authority struct{ Pool *pgxpool.Pool }

func (a Authority) Check(ctx context.Context, p scope.PrincipalRef, tenant string) (string, error) {
	if ctx == nil || a.Pool == nil || tenant == "" || strings.TrimSpace(tenant) != tenant || p.ID == "" || strings.TrimSpace(p.ID) != p.ID || (p.Kind != "user" && p.Kind != "service") {
		return "", scope.ErrDenied
	}
	const query = `SELECT revision FROM pangolin_security.tenant_memberships WHERE tenant_id=$1 AND principal_kind=$2 AND principal_id=$3 AND state='active'`
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == tenant {
		if ex, uowErr := pgexec.Current(ctx, false); uowErr == nil {
			return checkRow(ex.QueryRow(ctx, query, tenant, p.Kind, p.ID))
		} else if !errors.Is(uowErr, uow.ErrRequired) {
			return "", errors.Join(scope.ErrAuthorityUnavailable, uowErr)
		}
	}
	return checkRow(a.Pool.QueryRow(ctx, query, tenant, p.Kind, p.ID))
}

func checkRow(row pgx.Row) (string, error) {
	var revision int64
	err := row.Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", scope.ErrDenied
	}
	if err != nil {
		return "", errors.Join(scope.ErrAuthorityUnavailable, err)
	}
	if revision <= 0 {
		return "", scope.ErrAuthorityUnavailable
	}
	return strconv.FormatInt(revision, 10), nil
}
