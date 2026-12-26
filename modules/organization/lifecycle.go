package organization

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// JoinAsOwner is an explicit audited governance operation, never an implicit
// consequence of Enterprise ownership. It preserves the Org business owner ID.
func (s *Store) JoinAsOwner(ctx context.Context, c contracts.Command) error {
	if !commandValid(c) || c.Target.Kind != contracts.OrganizationKind {
		return scope.ErrInvalid
	}
	_, err := s.run(ctx, c.Target.TenantID, "enterprise.organization.join-as-owner", c.IdempotencyKey, c, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if !validUserPrincipal(b.Principal) {
			return nil, scope.ErrDenied
		}
		if err := lockTarget(work, c); err != nil {
			return nil, err
		}
		if err := s.activeTarget(work, c.Target); err != nil {
			return nil, err
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		var parent *string
		selQ := fmt.Sprintf("SELECT enterprise_id FROM %s WHERE tenant_id=%s AND id=%s%s", oe.tbl("pangolin_organization", "organizations"), d.Placeholder(1), d.Placeholder(2), oe.forUpdate())
		if err = oe.ex.QueryRow(work, selQ, c.Target.TenantID, c.Target.ID).Scan(&parent); err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, scope.ErrDenied
		}
		ref := scope.ScopeRef{TenantID: c.Target.TenantID, Kind: contracts.EnterpriseKind, ID: *parent}
		snapshot, err := s.snapshot(work, b.Principal, ref)
		if err != nil {
			return nil, err
		}
		if snapshot.Role != "owner" {
			return nil, scope.ErrDenied
		}
		if err = s.targetPermission(work, b, ref, "enterprise.organization.join-as-owner"); err != nil {
			return nil, err
		}
		if _, err = upsertRole(work, oe, "organization_memberships", "organization_id", c.Target.TenantID, c.Target.ID, b.Principal, "owner"); err != nil {
			return nil, err
		}
		if err = owner(work, c.Target, b.Principal, true); err != nil {
			return nil, err
		}
		version, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		_ = s.InvalidateScopeCache(work, c.Target)
		return struct{}{}, s.emit(work, b, c.Target, "organization.membership.changed", version, c.Target)
	})
	return err
}

func (s *Store) activeTarget(ctx context.Context, ref scope.ScopeRef) error {
	oe, err := executor(ctx, false)
	if err != nil {
		return err
	}
	d := oe.dialect
	var scopeState, orgState string
	var validOwners int
	q := fmt.Sprintf(
		"SELECT c.state,o.state,(SELECT COUNT(*) FROM %s own JOIN %s tm ON tm.tenant_id=own.tenant_id AND tm.principal_kind=own.principal_kind AND tm.principal_id=own.principal_id WHERE own.tenant_id=c.tenant_id AND own.scope_kind=c.scope_kind AND own.scope_id=c.scope_id AND own.principal_kind='user' AND own.state='active' AND tm.state='active') FROM %s c JOIN %s o ON o.tenant_id=c.tenant_id AND o.id=c.scope_id WHERE c.tenant_id=%s AND c.scope_kind=%s AND c.scope_id=%s",
		oe.tbl("pangolin_organization", "owners"),
		oe.tbl("pangolin_security", "tenant_memberships"),
		oe.tbl("pangolin", "resource_scopes"),
		oe.tbl("pangolin_organization", "organizations"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	err = oe.ex.QueryRow(ctx, q, ref.TenantID, ref.Kind, ref.ID).Scan(&scopeState, &orgState, &validOwners)
	if isNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if scopeState != "active" || orgState != "active" || validOwners <= 0 {
		return scope.ErrDenied
	}
	return nil
}

// Recover establishes a new effective owner after Tenant revocation. It requires
// dedicated Tenant recovery permission and records Audit/Outbox atomically.
func (s *Store) Recover(ctx context.Context, c contracts.Command, p scope.PrincipalRef) error {
	if !commandValid(c) || !validUserPrincipal(p) {
		return scope.ErrInvalid
	}
	_, err := s.run(ctx, c.Target.TenantID, "tenant.scope.recover", c.IdempotencyKey, recoveryInput{c, p}, func(work context.Context, b scope.ScopeBinding) (any, error) {
		if err := s.tenantPermission(work, b, "tenant.scope.recover"); err != nil {
			return nil, err
		}
		if err := lockTarget(work, c); err != nil {
			return nil, err
		}
		if _, err := s.options.Tenants.Check(work, p, c.Target.TenantID); err != nil {
			return nil, err
		}
		oe, err := executor(work, true)
		if err != nil {
			return nil, err
		}
		d := oe.dialect
		scopesTbl := oe.tbl("pangolin", "resource_scopes")
		var state string
		selQ := fmt.Sprintf("SELECT state FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s", scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		if err = oe.ex.QueryRow(work, selQ, c.Target.TenantID, c.Target.Kind, c.Target.ID).Scan(&state); err != nil {
			return nil, err
		}
		if state == "archived" {
			return nil, ErrConflict
		}
		table, column := "organization_memberships", "organization_id"
		if c.Target.Kind == contracts.EnterpriseKind {
			table, column = "enterprise_roles", "enterprise_id"
		}
		if _, err = upsertRole(work, oe, table, column, c.Target.TenantID, c.Target.ID, p, "owner"); err != nil {
			return nil, err
		}
		if err = owner(work, c.Target, p, true); err != nil {
			return nil, err
		}
		updScopes := fmt.Sprintf("UPDATE %s SET state='active' WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state<>'archived'", scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		if _, err = oe.ex.Exec(work, updScopes, c.Target.TenantID, c.Target.Kind, c.Target.ID); err != nil {
			return nil, err
		}
		scopeTable := "organizations"
		if c.Target.Kind == contracts.EnterpriseKind {
			scopeTable = "enterprises"
		}
		updTarget := fmt.Sprintf("UPDATE %s SET state='active' WHERE tenant_id=%s AND id=%s", oe.tbl("pangolin_organization", scopeTable), d.Placeholder(1), d.Placeholder(2))
		if _, err = oe.ex.Exec(work, updTarget, c.Target.TenantID, c.Target.ID); err != nil {
			return nil, err
		}
		version, err := bump(work, c.Target)
		if err != nil {
			return nil, err
		}
		_ = s.InvalidateScopeCache(work, c.Target)
		return struct{}{}, s.emit(work, b, c.Target, "scope.active", version, p)
	})
	return err
}

type recoveryInput struct {
	Command   contracts.Command
	Principal scope.PrincipalRef
}

// Bundle is a versioned logical export, independent of private SQL table names.
// Deployment exports after Drain, imports through the replacement's adapter, and
// reconciles the neutral catalog plus pending event/job owner references.
type Bundle struct {
	Version       int                      `json:"version"`
	Enterprises   []contracts.Enterprise   `json:"enterprises"`
	Organizations []contracts.Organization `json:"organizations"`
	Memberships   []contracts.Membership   `json:"memberships"`
	Roles         []RoleRecord             `json:"roles"`
	Grants        []GrantRecord            `json:"grants"`
	Restrictions  []Restriction            `json:"restrictions"`
	Catalog       []CatalogRecord          `json:"catalog"`
	Owners        []OwnerRecord            `json:"owners"`
}
type CatalogRecord struct {
	Ref     scope.ScopeRef
	State   string
	Version int64
}
type OwnerRecord struct {
	Ref       scope.ScopeRef
	Principal scope.PrincipalRef
	State     string
}
type RoleRecord struct {
	Ref         scope.ScopeRef
	Principal   scope.PrincipalRef
	Role, State string
	Version     int64
}
type GrantRecord = RoleRecord
type Restriction struct {
	Ref    scope.ScopeRef
	Action string
}

// EncodeBundle validates the stable wire version; transfer tooling owns signing,
// access control and storage. Neither payload nor files grant runtime authority.
func EncodeBundle(bundle Bundle) ([]byte, error) {
	if bundle.Version != 1 {
		return nil, scope.ErrInvalid
	}
	return json.Marshal(bundle)
}
