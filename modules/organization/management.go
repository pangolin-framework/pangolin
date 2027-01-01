package organization

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var _ contracts.Management = (*Store)(nil)

func (s *Store) run(ctx context.Context, tenant, action, key string, input any, fn func(context.Context, scope.ScopeBinding) (any, error)) ([]byte, error) {
	if _, err := s.actor(ctx, tenant); err != nil {
		return nil, err
	}
	if key == "" || len(key) > 128 {
		return nil, scope.ErrInvalid
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	var raw []byte
	ctx = orgCtxVar.With(ctx, orgCtx{schema: s.options.PrivateSchema, dialect: s.dialect})
	err = s.options.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		b, err := s.actor(work, tenant)
		if err != nil {
			return err
		}
		// Replaying a committed result is a new authorized operation. The
		// callback below is skipped on replay, so action authorization must run
		// before consulting the idempotency record.
		if err = s.authorizeInput(work, b, action, input); err != nil {
			return err
		}
		raw, _, err = s.options.Idempotency.Execute(work, action, key, body, func(c context.Context) ([]byte, error) {
			v, e := fn(c, b)
			if e != nil {
				return nil, e
			}
			return json.Marshal(v)
		})
		return err
	})
	return raw, err
}

func (s *Store) authorizeInput(ctx context.Context, b scope.ScopeBinding, action string, input any) error {
	switch c := input.(type) {
	case contracts.CreateEnterprise:
		return s.tenantPermission(ctx, b, action)
	case contracts.CreateOrganization:
		if c.EnterpriseID == nil {
			return s.tenantPermission(ctx, b, "tenant.organization.create")
		}
		return s.targetPermission(ctx, b, scope.ScopeRef{TenantID: c.TenantID, Kind: contracts.EnterpriseKind, ID: *c.EnterpriseID}, "enterprise.organization.create")
	case contracts.SetMembership:
		return s.targetPermission(ctx, b, c.Target, action)
	case contracts.RemoveMembership:
		return s.targetPermission(ctx, b, c.Target, action)
	case contracts.SetEnterpriseRole:
		return s.targetPermission(ctx, b, c.Target, action)
	case contracts.AssignEnterprise:
		if err := s.targetPermission(ctx, b, c.Target, action); err != nil {
			return err
		}
		if c.EnterpriseID != nil {
			return s.targetPermission(ctx, b, scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *c.EnterpriseID}, "enterprise.organization.attach")
		}
		return nil
	case recoveryInput:
		return s.tenantPermission(ctx, b, "tenant.scope.recover")
	case contracts.Command:
		if action == "scope.active" {
			return s.tenantPermission(ctx, b, "tenant.scope.recover")
		}
		if action == "scope.suspended" {
			return s.targetPermissionWithStates(ctx, b, c.Target, action, "active", "suspended")
		}
		if action == "scope.archived" {
			return s.targetPermissionWithStates(ctx, b, c.Target, action, "active", "archived")
		}
		if action == "enterprise.organization.join-as-owner" {
			if !validUserPrincipal(b.Principal) {
				return scope.ErrDenied
			}
			if err := s.activeTarget(ctx, c.Target); err != nil {
				return err
			}
			var parent *string
			oe, err := executor(ctx, false)
			if err != nil {
				return err
			}
			d := oe.dialect
			q := fmt.Sprintf("SELECT enterprise_id FROM %s WHERE tenant_id=%s AND id=%s", oe.tbl("pangolin_organization", "organizations"), d.Placeholder(1), d.Placeholder(2))
			if err = oe.ex.QueryRow(ctx, q, c.Target.TenantID, c.Target.ID).Scan(&parent); isNoRows(err) {
				return ErrNotFound
			} else if err != nil {
				return err
			}
			if parent == nil {
				return scope.ErrDenied
			}
			ref := scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *parent}
			snapshot, err := s.snapshot(ctx, b.Principal, ref)
			if err != nil {
				return err
			}
			if snapshot.Role != "owner" {
				return scope.ErrDenied
			}
			return s.targetPermission(ctx, b, ref, action)
		}
		return s.targetPermission(ctx, b, c.Target, action)
	default:
		return scope.ErrDenied
	}
}

func lockTarget(ctx context.Context, c contracts.Command) error {
	if !commandValid(c) {
		return scope.ErrInvalid
	}
	oe, err := executor(ctx, true)
	if err != nil {
		return err
	}
	d := oe.dialect
	q := fmt.Sprintf(
		"SELECT version FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s%s",
		oe.tbl("pangolin", "resource_scopes"), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), oe.forUpdate(),
	)
	var version int64
	err = oe.ex.QueryRow(ctx, q, c.Target.TenantID, c.Target.Kind, c.Target.ID).Scan(&version)
	if isNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if version != c.ExpectedVersion {
		return ErrConflict
	}
	return nil
}

func bump(ctx context.Context, target scope.ScopeRef) (int64, error) {
	oe, err := executor(ctx, true)
	if err != nil {
		return 0, err
	}
	d := oe.dialect
	scopesTbl := oe.tbl("pangolin", "resource_scopes")
	updScopes := fmt.Sprintf(
		"UPDATE %s SET version=version+1 WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s",
		scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	if _, err = oe.ex.Exec(ctx, updScopes, target.TenantID, target.Kind, target.ID); err != nil {
		return 0, err
	}
	selVer := fmt.Sprintf(
		"SELECT version FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s",
		scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var version int64
	if err = oe.ex.QueryRow(ctx, selVer, target.TenantID, target.Kind, target.ID).Scan(&version); err != nil {
		return 0, err
	}
	table := "organizations"
	if target.Kind == contracts.EnterpriseKind {
		table = "enterprises"
	}
	updTarget := fmt.Sprintf(
		"UPDATE %s SET version=%s WHERE tenant_id=%s AND id=%s",
		oe.tbl("pangolin_organization", table), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = oe.ex.Exec(ctx, updTarget, version, target.TenantID, target.ID)
	return version, err
}

func owner(ctx context.Context, target scope.ScopeRef, p scope.PrincipalRef, active bool) error {
	if !validUserPrincipal(p) {
		return scope.ErrInvalid
	}
	state := "revoked"
	if active {
		state = "active"
	}
	oe, err := executor(ctx, true)
	if err != nil {
		return err
	}
	d := oe.dialect
	tbl := oe.tbl("pangolin_organization", "owners")
	var query string
	if d.Engine == dbport.EngineMySQL {
		query = fmt.Sprintf(
			"INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,state) VALUES(%s) ON DUPLICATE KEY UPDATE state=VALUES(state)",
			tbl, d.Placeholders(1, 6),
		)
	} else {
		query = fmt.Sprintf(
			"INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,state) VALUES(%s) ON CONFLICT (tenant_id,scope_kind,scope_id,principal_kind,principal_id) DO UPDATE SET state=EXCLUDED.state",
			tbl, d.Placeholders(1, 6),
		)
	}
	_, err = oe.ex.Exec(ctx, query, target.TenantID, target.Kind, target.ID, p.Kind, p.ID, state)
	return err
}

func upsertRole(ctx context.Context, oe orgExecutor, table, idCol, tenantID, scopeID string, p scope.PrincipalRef, role string) (int64, error) {
	if !validUserPrincipal(p) {
		return 0, scope.ErrInvalid
	}
	d := oe.dialect
	tbl := oe.tbl("pangolin_organization", table)
	quotedIDCol := d.Identifier(idCol)
	var query string
	if d.Engine == dbport.EngineMySQL {
		query = fmt.Sprintf(
			"INSERT INTO %s(tenant_id,%s,principal_kind,principal_id,role) VALUES(%s) ON DUPLICATE KEY UPDATE role=VALUES(role),state='active',version=version+1",
			tbl, quotedIDCol, d.Placeholders(1, 5),
		)
	} else {
		query = fmt.Sprintf(
			"INSERT INTO %s AS cur(tenant_id,%s,principal_kind,principal_id,role) VALUES(%s) ON CONFLICT (tenant_id,%s,principal_kind,principal_id) DO UPDATE SET role=EXCLUDED.role,state='active',version=cur.version+1",
			tbl, quotedIDCol, d.Placeholders(1, 5), quotedIDCol,
		)
	}
	if _, err := oe.ex.Exec(ctx, query, tenantID, scopeID, p.Kind, p.ID, role); err != nil {
		return 0, err
	}
	selSQL := fmt.Sprintf(
		"SELECT version FROM %s WHERE tenant_id=%s AND %s=%s AND principal_kind=%s AND principal_id=%s",
		tbl, d.Placeholder(1), quotedIDCol, d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var version int64
	if err := oe.ex.QueryRow(ctx, selSQL, tenantID, scopeID, p.Kind, p.ID).Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

func preserveOwner(ctx context.Context, target scope.ScopeRef, p scope.PrincipalRef) error {
	oe, err := executor(ctx, false)
	if err != nil {
		return err
	}
	d := oe.dialect
	ownersTbl := oe.tbl("pangolin_organization", "owners")
	tmTbl := oe.tbl("pangolin_security", "tenant_memberships")
	var ownsCount, activeCount int
	q := fmt.Sprintf(
		"SELECT (SELECT COUNT(*) FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND state='active'),(SELECT COUNT(*) FROM %s o JOIN %s t ON t.tenant_id=o.tenant_id AND t.principal_kind=o.principal_kind AND t.principal_id=o.principal_id WHERE o.tenant_id=%s AND o.scope_kind=%s AND o.scope_id=%s AND o.principal_kind='user' AND o.state='active' AND t.state='active')",
		ownersTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		ownersTbl, tmTbl, d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	err = oe.ex.QueryRow(ctx, q, target.TenantID, target.Kind, target.ID, p.Kind, p.ID, target.TenantID, target.Kind, target.ID).Scan(&ownsCount, &activeCount)
	if err != nil {
		return err
	}
	if ownsCount > 0 && activeCount <= 1 {
		return ErrLastOwner
	}
	return nil
}

func (s *Store) CreateEnterprise(ctx context.Context, c contracts.CreateEnterprise) (contracts.Enterprise, error) {
	var result contracts.Enterprise
	if !validSlug(c.Slug) {
		return result, scope.ErrInvalid
	}
	raw, err := s.run(ctx, c.TenantID, "tenant.enterprise.create", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if !validUserPrincipal(b.Principal) {
			return nil, scope.ErrDenied
		}
		if err := s.tenantPermission(work, b, "tenant.enterprise.create"); err != nil {
			return nil, err
		}
		ref := scope.ScopeRef{TenantID: c.TenantID, Kind: contracts.EnterpriseKind, ID: newID()}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id) VALUES(%s)", oe.tbl("pangolin", "resource_scopes"), d.Placeholders(1, 3)), ref.TenantID, ref.Kind, ref.ID); err != nil {
			return nil, err
		}
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,id,slug) VALUES(%s)", oe.tbl("pangolin_organization", "enterprises"), d.Placeholders(1, 3)), ref.TenantID, ref.ID, c.Slug); err != nil {
			return nil, err
		}
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,enterprise_id,principal_kind,principal_id,role) VALUES(%s,'owner')", oe.tbl("pangolin_organization", "enterprise_roles"), d.Placeholders(1, 4)), ref.TenantID, ref.ID, b.Principal.Kind, b.Principal.ID); err != nil {
			return nil, err
		}
		if err = owner(work, ref, b.Principal, true); err != nil {
			return nil, err
		}
		v := contracts.Enterprise{Ref: ref, Slug: c.Slug, State: "active", Version: 1}
		_ = s.InvalidateScopeCache(work, ref)
		return v, s.emit(work, b, ref, "enterprise.created", 1, v)
	})
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

func (s *Store) CreateOrganization(ctx context.Context, c contracts.CreateOrganization) (contracts.Organization, error) {
	var result contracts.Organization
	if !validSlug(c.Slug) {
		return result, scope.ErrInvalid
	}
	raw, err := s.run(ctx, c.TenantID, "tenant.organization.create", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if !validUserPrincipal(b.Principal) {
			return nil, scope.ErrDenied
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		if c.EnterpriseID == nil {
			if err := s.tenantPermission(work, b, "tenant.organization.create"); err != nil {
				return nil, err
			}
		} else {
			entRef := scope.ScopeRef{TenantID: c.TenantID, Kind: contracts.EnterpriseKind, ID: *c.EnterpriseID}
			if scope.Validate(entRef) != nil || !validOrganizationID(entRef.ID) {
				return nil, ErrNotFound
			}
			var parentState string
			lockParentQ := fmt.Sprintf(
				"SELECT state FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s%s",
				oe.tbl("pangolin", "resource_scopes"), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), oe.forUpdate(),
			)
			if err = oe.ex.QueryRow(work, lockParentQ, c.TenantID, contracts.EnterpriseKind, *c.EnterpriseID).Scan(&parentState); isNoRows(err) {
				return nil, ErrNotFound
			} else if err != nil {
				return nil, err
			}
			if parentState != "active" {
				return nil, ErrConflict
			}
			if err := s.targetPermission(work, b, entRef, "enterprise.organization.create"); err != nil {
				return nil, err
			}
		}
		ref := scope.ScopeRef{TenantID: c.TenantID, Kind: contracts.OrganizationKind, ID: newID()}
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id) VALUES(%s)", oe.tbl("pangolin", "resource_scopes"), d.Placeholders(1, 3)), ref.TenantID, ref.Kind, ref.ID); err != nil {
			return nil, err
		}
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,id,slug,enterprise_id) VALUES(%s)", oe.tbl("pangolin_organization", "organizations"), d.Placeholders(1, 4)), ref.TenantID, ref.ID, c.Slug, c.EnterpriseID); err != nil {
			return nil, err
		}
		if _, err = oe.ex.Exec(work, fmt.Sprintf("INSERT INTO %s(tenant_id,organization_id,principal_kind,principal_id,role) VALUES(%s,'owner')", oe.tbl("pangolin_organization", "organization_memberships"), d.Placeholders(1, 4)), ref.TenantID, ref.ID, b.Principal.Kind, b.Principal.ID); err != nil {
			return nil, err
		}
		if err = owner(work, ref, b.Principal, true); err != nil {
			return nil, err
		}
		v := contracts.Organization{Ref: ref, EnterpriseID: c.EnterpriseID, Slug: c.Slug, State: "active", Version: 1}
		_ = s.InvalidateScopeCache(work, ref)
		return v, s.emit(work, b, ref, "organization.created", 1, v)
	})
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

func (s *Store) SetOrganizationMembership(ctx context.Context, c contracts.SetMembership) (contracts.Membership, error) {
	var result contracts.Membership
	if !commandValid(c.Command) || c.Target.Kind != contracts.OrganizationKind || !validUserPrincipal(c.Principal) || (c.Role != "owner" && c.Role != "member") {
		return result, scope.ErrInvalid
	}
	raw, err := s.run(ctx, c.Target.TenantID, "organization.membership.set", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := lockTarget(work, c.Command); err != nil {
			return nil, err
		}
		if err := s.targetPermission(work, b, c.Target, "organization.membership.set"); err != nil {
			return nil, err
		}
		if _, err := s.options.Tenants.Check(work, c.Principal, c.Target.TenantID); err != nil {
			return nil, err
		}
		if c.Role != "owner" {
			if err := preserveOwner(work, c.Target, c.Principal); err != nil {
				return nil, err
			}
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		version, err := upsertRole(work, oe, "organization_memberships", "organization_id", c.Target.TenantID, c.Target.ID, c.Principal, c.Role)
		if err != nil {
			return nil, err
		}
		if err = owner(work, c.Target, c.Principal, c.Role == "owner"); err != nil {
			return nil, err
		}
		revision, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		v := contracts.Membership{TenantID: c.Target.TenantID, OrganizationID: c.Target.ID, Principal: c.Principal, Role: c.Role, State: "active", Version: version}
		_ = s.InvalidateScopeCache(work, c.Target)
		return v, s.emit(work, b, c.Target, "organization.membership.changed", revision, v)
	})
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

func (s *Store) RemoveOrganizationMembership(ctx context.Context, c contracts.RemoveMembership) error {
	if !commandValid(c.Command) || c.Target.Kind != contracts.OrganizationKind || !validUserPrincipal(c.Principal) {
		return scope.ErrInvalid
	}
	_, err := s.run(ctx, c.Target.TenantID, "organization.membership.remove", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := lockTarget(work, c.Command); err != nil {
			return nil, err
		}
		if err := s.targetPermission(work, b, c.Target, "organization.membership.remove"); err != nil {
			return nil, err
		}
		if err := preserveOwner(work, c.Target, c.Principal); err != nil {
			return nil, err
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		q := fmt.Sprintf(
			"UPDATE %s SET state='revoked',version=version+1 WHERE tenant_id=%s AND organization_id=%s AND principal_kind=%s AND principal_id=%s AND state='active'",
			oe.tbl("pangolin_organization", "organization_memberships"), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		res, err := oe.ex.Exec(work, q, c.Target.TenantID, c.Target.ID, c.Principal.Kind, c.Principal.ID)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected != 1 {
			return nil, ErrNotFound
		}
		if err = owner(work, c.Target, c.Principal, false); err != nil {
			return nil, err
		}
		revision, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		_ = s.InvalidateScopeCache(work, c.Target)
		return struct{}{}, s.emit(work, b, c.Target, "organization.membership.removed", revision, c.Principal)
	})
	return err
}

func (s *Store) SetEnterpriseRole(ctx context.Context, c contracts.SetEnterpriseRole) error {
	if !commandValid(c.Command) || c.Target.Kind != contracts.EnterpriseKind || !validUserPrincipal(c.Principal) || (c.Role != "owner" && c.Role != "manager") {
		return scope.ErrInvalid
	}
	_, err := s.run(ctx, c.Target.TenantID, "enterprise.role.set", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := lockTarget(work, c.Command); err != nil {
			return nil, err
		}
		if err := s.targetPermission(work, b, c.Target, "enterprise.role.set"); err != nil {
			return nil, err
		}
		if _, err := s.options.Tenants.Check(work, c.Principal, c.Target.TenantID); err != nil {
			return nil, err
		}
		if c.Role != "owner" {
			if err := preserveOwner(work, c.Target, c.Principal); err != nil {
				return nil, err
			}
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		if _, err = upsertRole(work, oe, "enterprise_roles", "enterprise_id", c.Target.TenantID, c.Target.ID, c.Principal, c.Role); err != nil {
			return nil, err
		}
		if err = owner(work, c.Target, c.Principal, c.Role == "owner"); err != nil {
			return nil, err
		}
		revision, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		_ = s.InvalidateScopeCache(work, c.Target)
		return struct{}{}, s.emit(work, b, c.Target, "enterprise.role.changed", revision, c)
	})
	return err
}

func (s *Store) AssignEnterprise(ctx context.Context, c contracts.AssignEnterprise) (contracts.Organization, error) {
	var result contracts.Organization
	if !commandValid(c.Command) || c.Target.Kind != contracts.OrganizationKind {
		return result, scope.ErrInvalid
	}
	raw, err := s.run(ctx, c.Target.TenantID, "organization.transfer", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := lockTarget(work, c.Command); err != nil {
			return nil, err
		}
		if err := s.targetPermission(work, b, c.Target, "organization.transfer"); err != nil {
			return nil, err
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		orgsTbl := oe.tbl("pangolin_organization", "organizations")
		var old *string
		var slug, state string
		selQ := fmt.Sprintf("SELECT enterprise_id,slug,state FROM %s WHERE tenant_id=%s AND id=%s%s", orgsTbl, d.Placeholder(1), d.Placeholder(2), oe.forUpdate())
		if err = oe.ex.QueryRow(work, selQ, c.Target.TenantID, c.Target.ID).Scan(&old, &slug, &state); err != nil {
			return nil, err
		}
		for _, parent := range []struct {
			id     *string
			action string
		}{{old, "enterprise.organization.detach"}, {c.EnterpriseID, "enterprise.organization.attach"}} {
			if parent.id != nil {
				if err = s.targetPermission(work, b, scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *parent.id}, parent.action); err != nil {
					return nil, err
				}
			}
		}
		updQ := fmt.Sprintf("UPDATE %s SET enterprise_id=%s WHERE tenant_id=%s AND id=%s", orgsTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		if _, err = oe.ex.Exec(work, updQ, c.EnterpriseID, c.Target.TenantID, c.Target.ID); err != nil {
			return nil, err
		}
		revision, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		v := contracts.Organization{Ref: c.Target, EnterpriseID: c.EnterpriseID, Slug: slug, State: state, Version: revision}
		invRefs := []scope.ScopeRef{c.Target}
		if old != nil {
			invRefs = append(invRefs, scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *old})
		}
		if c.EnterpriseID != nil {
			invRefs = append(invRefs, scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *c.EnterpriseID})
		}
		_ = s.InvalidateScopeCache(work, invRefs...)
		return v, s.emit(work, b, c.Target, "organization.transferred", revision, v)
	})
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

func (s *Store) state(ctx context.Context, c contracts.Command, state string) error {
	if !commandValid(c) {
		return scope.ErrInvalid
	}
	_, err := s.run(ctx, c.Target.TenantID, "scope."+state, c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := lockTarget(work, c); err != nil {
			return nil, err
		}
		if state == "active" {
			if err := s.tenantPermission(work, b, "tenant.scope.recover"); err != nil {
				return nil, err
			}
		} else if err := s.targetPermission(work, b, c.Target, "scope."+state); err != nil {
			return nil, err
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		scopesTbl := oe.tbl("pangolin", "resource_scopes")
		if state == "active" {
			var previous string
			var validOwners int
			q := fmt.Sprintf(
				"SELECT c.state,(SELECT COUNT(*) FROM %s own JOIN %s tm ON tm.tenant_id=own.tenant_id AND tm.principal_kind=own.principal_kind AND tm.principal_id=own.principal_id WHERE own.tenant_id=c.tenant_id AND own.scope_kind=c.scope_kind AND own.scope_id=c.scope_id AND own.principal_kind='user' AND own.state='active' AND tm.state='active') FROM %s c WHERE c.tenant_id=%s AND c.scope_kind=%s AND c.scope_id=%s",
				oe.tbl("pangolin_organization", "owners"),
				oe.tbl("pangolin_security", "tenant_memberships"),
				scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			)
			if err = oe.ex.QueryRow(work, q, c.Target.TenantID, c.Target.Kind, c.Target.ID).Scan(&previous, &validOwners); err != nil {
				return nil, err
			}
			if previous == "archived" || previous == "ownerless" || validOwners <= 0 {
				return nil, ErrConflict
			}
		}
		if state == "archived" {
			used, err := s.options.UseChecker.InUse(work, c.Target)
			if err != nil {
				return nil, err
			}
			if used {
				return nil, ErrInUse
			}
			if s.options.ExtraUseCheckers != nil {
				if err := s.options.ExtraUseCheckers.CheckAll(work, c.Target); err != nil {
					return nil, err
				}
			}
			if c.Target.Kind == contracts.EnterpriseKind {
				var n int
				q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE tenant_id=%s AND enterprise_id=%s", oe.tbl("pangolin_organization", "organizations"), d.Placeholder(1), d.Placeholder(2))
				if err = oe.ex.QueryRow(work, q, c.Target.TenantID, c.Target.ID).Scan(&n); err != nil {
					return nil, err
				}
				if n > 0 {
					return nil, ErrInUse
				}
			}
		}
		updScopes := fmt.Sprintf("UPDATE %s SET state=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s", scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		if _, err = oe.ex.Exec(work, updScopes, state, c.Target.TenantID, c.Target.Kind, c.Target.ID); err != nil {
			return nil, err
		}
		table := "organizations"
		if c.Target.Kind == contracts.EnterpriseKind {
			table = "enterprises"
		}
		updTarget := fmt.Sprintf("UPDATE %s SET state=%s WHERE tenant_id=%s AND id=%s", oe.tbl("pangolin_organization", table), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		if _, err = oe.ex.Exec(work, updTarget, state, c.Target.TenantID, c.Target.ID); err != nil {
			return nil, err
		}
		revision, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		_ = s.InvalidateScopeCache(work, c.Target)
		return struct{}{}, s.emit(work, b, c.Target, "scope."+state, revision, c.Target)
	})
	return err
}

func (s *Store) Suspend(c context.Context, v contracts.Command) error {
	return s.state(c, v, "suspended")
}
func (s *Store) Resume(c context.Context, v contracts.Command) error { return s.state(c, v, "active") }
func (s *Store) Archive(c context.Context, v contracts.Command) error {
	return s.state(c, v, "archived")
}
func (s *Store) ListMyOrganizations(ctx context.Context, page contracts.PageRequest) (contracts.OrganizationPage, error) {
	b, err := s.actorFromContext(ctx)
	if err != nil {
		return contracts.OrganizationPage{}, err
	}
	return s.list(ctx, b, page, nil)
}
func (s *Store) actorFromContext(ctx context.Context) (scope.ScopeBinding, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return b, scope.ErrDenied
	}
	return s.actor(ctx, b.Ref.TenantID)
}
func (s *Store) ListEnterpriseOrganizations(ctx context.Context, ref scope.ScopeRef, page contracts.PageRequest) (contracts.OrganizationPage, error) {
	b, err := s.actor(ctx, ref.TenantID)
	if err != nil {
		return contracts.OrganizationPage{}, err
	}
	if ref.Kind != contracts.EnterpriseKind {
		return contracts.OrganizationPage{}, scope.ErrInvalid
	}
	if err = s.targetPermission(ctx, b, ref, "enterprise.organizations.list"); err != nil {
		return contracts.OrganizationPage{}, err
	}
	return s.list(ctx, b, page, &ref.ID)
}
func (s *Store) list(ctx context.Context, b scope.ScopeBinding, page contracts.PageRequest, parent *string) (contracts.OrganizationPage, error) {
	var result contracts.OrganizationPage
	limit, err := pageLimit(page.Limit)
	if err != nil {
		return result, err
	}
	cursor, err := decodeCursor(page.Cursor)
	if err != nil {
		return result, err
	}
	d := s.dialect
	orgsTbl := s.tbl("pangolin_organization", "organizations")
	memTbl := s.tbl("pangolin_organization", "organization_memberships")
	// This explicitly authorized metadata Port never grants a business owner union.
	var rows authRows
	if parent != nil {
		q := fmt.Sprintf(
			"SELECT o.id,o.enterprise_id,o.slug,o.state,o.version FROM %s o WHERE o.tenant_id=%s AND o.id>%s AND o.enterprise_id=%s ORDER BY o.id LIMIT %s",
			orgsTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		rows, err = s.authority.Query(ctx, q, b.Ref.TenantID, cursor, *parent, limit+1)
	} else {
		q := fmt.Sprintf(
			"SELECT o.id,o.enterprise_id,o.slug,o.state,o.version FROM %s o WHERE o.tenant_id=%s AND o.id>%s AND EXISTS(SELECT 1 FROM %s m WHERE m.tenant_id=o.tenant_id AND m.organization_id=o.id AND m.principal_kind=%s AND m.principal_id=%s AND m.state='active') ORDER BY o.id LIMIT %s",
			orgsTbl, d.Placeholder(1), d.Placeholder(2), memTbl, d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		rows, err = s.authority.Query(ctx, q, b.Ref.TenantID, cursor, b.Principal.Kind, b.Principal.ID, limit+1)
	}
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var o contracts.Organization
		o.Ref.TenantID = b.Ref.TenantID
		o.Ref.Kind = contracts.OrganizationKind
		if err = rows.Scan(&o.Ref.ID, &o.EnterpriseID, &o.Slug, &o.State, &o.Version); err != nil {
			return result, err
		}
		result.Items = append(result.Items, o)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	built, err := paging.BuildPage(result.Items, 0, paging.NormalizedRequest{Limit: limit, Cursor: page.Cursor}, func(last contracts.Organization) (string, error) {
		return encodeCursor(last.Ref.ID), nil
	})
	if err != nil {
		return result, err
	}
	return contracts.OrganizationPage{Items: built.Items, NextCursor: built.NextCursor}, nil
}
