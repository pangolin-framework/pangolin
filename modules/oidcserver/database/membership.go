package database

import (
	"context"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

// CatalogMembership adapts the built-in organization provider for durable
// grants. The provider's signed revision is local to one Store. Its live
// membership decision remains authoritative. Organization mutations advance
// the neutral resource_scopes version in the same transaction.
type CatalogMembership struct {
	Membership scope.MembershipChecker
	Tenants    tenancy.Authority
	Dialect    database.Dialect
}

func (m CatalogMembership) CheckMembership(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	if m.Membership == nil || m.Tenants == nil || scope.Validate(ref) != nil || ref.Kind == "tenant" {
		return "", scope.ErrDenied
	}
	ex, tenant, err := current(ctx)
	if err != nil {
		return "", err
	}
	if tenant != ref.TenantID {
		return "", scope.ErrDenied
	}
	d := m.Dialect.Effective()
	p := d.Placeholder
	q := "SELECT version FROM " + d.Table("pangolin", "resource_scopes") + " WHERE tenant_id=" + p(1) + " AND scope_kind=" + p(2) + " AND scope_id=" + p(3) + " AND state='active'"
	version := func() (int64, error) {
		var v int64
		err := ex.QueryRow(ctx, q, tenant, ref.Kind, ref.ID).Scan(&v)
		return v, err
	}
	// Bracket the live decision so a concurrent rejoin cannot bind a stale
	// membership decision to a newer scope revision at READ COMMITTED.
	before, err := version()
	if err != nil {
		return "", err
	}
	tenantRev, err := m.Tenants.Check(ctx, principal, tenant)
	if err != nil {
		return "", err
	}
	local, err := m.Membership.CheckMembership(ctx, principal, ref)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(local) == "" || strings.TrimSpace(tenantRev) == "" {
		return "", scope.ErrAuthorityUnavailable
	}
	after, err := version()
	if err != nil {
		return "", err
	}
	if before != after {
		return "", scope.ErrDenied
	}
	return strconv.FormatInt(after, 10) + ":" + tenantRev, nil
}
