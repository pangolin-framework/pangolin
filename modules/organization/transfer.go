package organization

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func validState(s string) bool {
	return s == "active" || s == "suspended" || s == "archived" || s == "ownerless"
}
func validateBundle(b Bundle, tenant string) error {
	if b.Version != 1 || tenant == "" {
		return scope.ErrInvalid
	}
	refs := map[scope.ScopeRef]CatalogRecord{}
	for _, c := range b.Catalog {
		if scope.Validate(c.Ref) != nil || !validOrganizationID(c.Ref.ID) || c.Ref.TenantID != tenant || !validState(c.State) || c.Version < 1 || (c.Ref.Kind != contracts.EnterpriseKind && c.Ref.Kind != contracts.OrganizationKind) {
			return scope.ErrInvalid
		}
		if _, ok := refs[c.Ref]; ok {
			return scope.ErrInvalid
		}
		refs[c.Ref] = c
	}
	seen := map[scope.ScopeRef]bool{}
	entSlugs := map[string]bool{}
	for _, e := range b.Enterprises {
		c, ok := refs[e.Ref]
		if !ok || e.Ref.Kind != contracts.EnterpriseKind || !validSlug(e.Slug) || e.State != c.State || e.Version != c.Version || seen[e.Ref] || entSlugs[e.Slug] {
			return scope.ErrInvalid
		}
		seen[e.Ref] = true
		entSlugs[e.Slug] = true
	}
	orgSlugs := map[string]bool{}
	for _, o := range b.Organizations {
		c, ok := refs[o.Ref]
		if !ok || o.Ref.Kind != contracts.OrganizationKind || !validSlug(o.Slug) || o.State != c.State || o.Version != c.Version || seen[o.Ref] || orgSlugs[o.Slug] {
			return scope.ErrInvalid
		}
		seen[o.Ref] = true
		orgSlugs[o.Slug] = true
		if o.EnterpriseID != nil {
			if _, ok = refs[scope.ScopeRef{TenantID: tenant, Kind: contracts.EnterpriseKind, ID: *o.EnterpriseID}]; !ok {
				return scope.ErrInvalid
			}
		}
	}
	if len(seen) != len(refs) {
		return scope.ErrInvalid
	}
	type memberKey struct {
		Ref       scope.ScopeRef
		Principal scope.PrincipalRef
	}
	seenMemberships := map[memberKey]bool{}
	for _, m := range b.Memberships {
		orgRef := scope.ScopeRef{TenantID: m.TenantID, Kind: contracts.OrganizationKind, ID: m.OrganizationID}
		if m.TenantID != tenant {
			return scope.ErrInvalid
		}
		if _, ok := refs[orgRef]; !ok || !validUserPrincipal(m.Principal) || (m.Role != "owner" && m.Role != "member") || (m.State != "active" && m.State != "revoked") || m.Version < 1 {
			return scope.ErrInvalid
		}
		mk := memberKey{Ref: orgRef, Principal: m.Principal}
		if seenMemberships[mk] {
			return scope.ErrInvalid
		}
		seenMemberships[mk] = true
	}
	seenRoles := map[memberKey]bool{}
	for _, r := range b.Roles {
		if r.Ref.TenantID != tenant {
			return scope.ErrInvalid
		}
		if _, ok := refs[r.Ref]; !ok || r.Ref.Kind != contracts.EnterpriseKind || !validUserPrincipal(r.Principal) || (r.Role != "owner" && r.Role != "manager") || (r.State != "active" && r.State != "revoked") || r.Version < 1 {
			return scope.ErrInvalid
		}
		rk := memberKey{Ref: r.Ref, Principal: r.Principal}
		if seenRoles[rk] {
			return scope.ErrInvalid
		}
		seenRoles[rk] = true
	}
	seenGrants := map[memberKey]bool{}
	for _, g := range b.Grants {
		if g.Ref.TenantID != tenant {
			return scope.ErrInvalid
		}
		if _, ok := refs[g.Ref]; !ok || g.Principal.Kind != "service" || !validPrincipal(g.Principal) || strings.TrimSpace(g.Role) == "" || strings.TrimSpace(g.Role) != g.Role || (g.State != "active" && g.State != "revoked") || g.Version < 1 {
			return scope.ErrInvalid
		}
		gk := memberKey{Ref: g.Ref, Principal: g.Principal}
		if seenGrants[gk] {
			return scope.ErrInvalid
		}
		seenGrants[gk] = true
	}
	expectedOwners := map[memberKey]bool{}
	activeOwnerCount := map[scope.ScopeRef]int{}
	for _, m := range b.Memberships {
		if m.Role == "owner" && m.State == "active" {
			ref := scope.ScopeRef{TenantID: m.TenantID, Kind: contracts.OrganizationKind, ID: m.OrganizationID}
			expectedOwners[memberKey{ref, m.Principal}] = true
			activeOwnerCount[ref]++
		}
	}
	for _, r := range b.Roles {
		if r.Role == "owner" && r.State == "active" {
			expectedOwners[memberKey{r.Ref, r.Principal}] = true
			activeOwnerCount[r.Ref]++
		}
	}
	for ref, c := range refs {
		if c.State == "active" && activeOwnerCount[ref] == 0 {
			return scope.ErrInvalid
		}
	}
	seenOwners := map[memberKey]bool{}
	for _, o := range b.Owners {
		if o.Ref.TenantID != tenant {
			return scope.ErrInvalid
		}
		if _, ok := refs[o.Ref]; !ok || !validUserPrincipal(o.Principal) || (o.State != "active" && o.State != "revoked") {
			return scope.ErrInvalid
		}
		key := memberKey{o.Ref, o.Principal}
		if seenOwners[key] {
			return scope.ErrInvalid
		}
		seenOwners[key] = true
		if o.State == "active" {
			if !expectedOwners[key] {
				return scope.ErrInvalid
			}
			delete(expectedOwners, key)
		}
	}
	if len(expectedOwners) != 0 {
		return scope.ErrInvalid
	}
	type restKey struct {
		Ref    scope.ScopeRef
		Action string
	}
	seenRest := map[restKey]bool{}
	for _, r := range b.Restrictions {
		_, ok := refs[r.Ref]
		if r.Ref == (scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}) {
			ok = true
		}
		if !ok || strings.TrimSpace(r.Action) == "" || strings.TrimSpace(r.Action) != r.Action {
			return scope.ErrInvalid
		}
		rk := restKey{Ref: r.Ref, Action: r.Action}
		if seenRest[rk] {
			return scope.ErrInvalid
		}
		seenRest[rk] = true
	}
	return nil
}

// DecodeBundle accepts only the versioned logical migration schema. Callers
// authenticate and protect the file separately; it is never an authority token.
func DecodeBundle(raw []byte) (Bundle, error) {
	var b Bundle
	if len(raw) == 0 || len(raw) > 16<<20 {
		return b, scope.ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil || b.Version != 1 {
		return Bundle{}, scope.ErrInvalid
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Bundle{}, scope.ErrInvalid
	}
	return b, nil
}

// Export is a deployment operation after Drain. All rows come from one bounded
// repeatable-read snapshot. It includes revoked roles and tombstones.
func (s *Store) Export(ctx context.Context) (Bundle, error) {
	result := Bundle{Version: 1}
	b, err := s.actorFromContext(ctx)
	if err != nil {
		return result, err
	}
	if err = s.tenantPermission(ctx, b, "tenant.organization.export"); err != nil {
		return result, err
	}
	tx, err := s.authority.BeginReadTx(ctx)
	if err != nil {
		return result, err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(clean)
	}()
	d := s.dialect
	p1 := d.Placeholder(1)
	read := func(query string, scan func(authRows) error) error {
		rows, e := tx.Query(ctx, query, b.Ref.TenantID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			if e = scan(rows); e != nil {
				return e
			}
		}
		return rows.Err()
	}
	err = read(fmt.Sprintf("SELECT tenant_id,id,slug,state,version FROM %s WHERE tenant_id=%s ORDER BY id", s.tbl("pangolin_organization", "enterprises"), p1), func(r authRows) error {
		v := contracts.Enterprise{}
		v.Ref.Kind = contracts.EnterpriseKind
		e := r.Scan(&v.Ref.TenantID, &v.Ref.ID, &v.Slug, &v.State, &v.Version)
		result.Enterprises = append(result.Enterprises, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,id,enterprise_id,slug,state,version FROM %s WHERE tenant_id=%s ORDER BY id", s.tbl("pangolin_organization", "organizations"), p1), func(r authRows) error {
		v := contracts.Organization{}
		v.Ref.Kind = contracts.OrganizationKind
		e := r.Scan(&v.Ref.TenantID, &v.Ref.ID, &v.EnterpriseID, &v.Slug, &v.State, &v.Version)
		result.Organizations = append(result.Organizations, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,organization_id,principal_kind,principal_id,role,state,version FROM %s WHERE tenant_id=%s ORDER BY organization_id,principal_kind,principal_id", s.tbl("pangolin_organization", "organization_memberships"), p1), func(r authRows) error {
		v := contracts.Membership{}
		e := r.Scan(&v.TenantID, &v.OrganizationID, &v.Principal.Kind, &v.Principal.ID, &v.Role, &v.State, &v.Version)
		result.Memberships = append(result.Memberships, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,enterprise_id,principal_kind,principal_id,role,state,version FROM %s WHERE tenant_id=%s ORDER BY enterprise_id,principal_kind,principal_id", s.tbl("pangolin_organization", "enterprise_roles"), p1), func(r authRows) error {
		v := RoleRecord{}
		v.Ref.Kind = contracts.EnterpriseKind
		e := r.Scan(&v.Ref.TenantID, &v.Ref.ID, &v.Principal.Kind, &v.Principal.ID, &v.Role, &v.State, &v.Version)
		result.Roles = append(result.Roles, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,principal_kind,principal_id,role,state,version FROM %s WHERE tenant_id=%s ORDER BY scope_kind,scope_id,principal_id", s.tbl("pangolin_organization", "scope_grants"), p1), func(r authRows) error {
		v := GrantRecord{}
		e := r.Scan(&v.Ref.TenantID, &v.Ref.Kind, &v.Ref.ID, &v.Principal.Kind, &v.Principal.ID, &v.Role, &v.State, &v.Version)
		result.Grants = append(result.Grants, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,action FROM %s WHERE tenant_id=%s ORDER BY scope_kind,scope_id,action", s.tbl("pangolin_organization", "restrictions"), p1), func(r authRows) error {
		v := Restriction{}
		e := r.Scan(&v.Ref.TenantID, &v.Ref.Kind, &v.Ref.ID, &v.Action)
		result.Restrictions = append(result.Restrictions, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,principal_kind,principal_id,state FROM %s WHERE tenant_id=%s ORDER BY scope_kind,scope_id,principal_kind,principal_id", s.tbl("pangolin_organization", "owners"), p1), func(r authRows) error {
		v := OwnerRecord{}
		e := r.Scan(&v.Ref.TenantID, &v.Ref.Kind, &v.Ref.ID, &v.Principal.Kind, &v.Principal.ID, &v.State)
		result.Owners = append(result.Owners, v)
		return e
	})
	if err != nil {
		return result, err
	}
	err = read(fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,state,version FROM %s WHERE tenant_id=%s AND scope_kind IN('org.enterprise','org.organization') ORDER BY scope_kind,scope_id", s.tbl("pangolin", "resource_scopes"), p1), func(r authRows) error {
		v := CatalogRecord{}
		e := r.Scan(&v.Ref.TenantID, &v.Ref.Kind, &v.Ref.ID, &v.State, &v.Version)
		result.Catalog = append(result.Catalog, v)
		return e
	})
	if err != nil {
		return result, err
	}
	if err = validateBundle(result, b.Ref.TenantID); err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// Import restores a drained deployment into an empty private schema. Existing
// neutral IDs must match exactly; no owner or revision is reassigned. Failure
// rolls back every imported row together with the required Audit/Outbox record.
func (s *Store) Import(ctx context.Context, bundle Bundle) error {
	b, err := s.actorFromContext(ctx)
	if err != nil {
		return err
	}
	if err = validateBundle(bundle, b.Ref.TenantID); err != nil {
		return err
	}
	ctx = orgCtxVar.With(ctx, orgCtx{schema: s.options.PrivateSchema, dialect: s.dialect})
	return s.options.Manager.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		b, err := s.actorFromContext(work)
		if err != nil {
			return err
		}
		if err = s.tenantPermission(work, b, "tenant.organization.import"); err != nil {
			return err
		}
		oe, err := executor(work, true)
		if err != nil {
			return err
		}
		d := oe.dialect
		var n int
		countQ := fmt.Sprintf(
			"SELECT (SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)+(SELECT COUNT(*) FROM %s WHERE tenant_id=%s)",
			oe.tbl("pangolin_organization", "enterprises"), d.Placeholder(1),
			oe.tbl("pangolin_organization", "organizations"), d.Placeholder(2),
			oe.tbl("pangolin_organization", "organization_memberships"), d.Placeholder(3),
			oe.tbl("pangolin_organization", "enterprise_roles"), d.Placeholder(4),
			oe.tbl("pangolin_organization", "scope_grants"), d.Placeholder(5),
			oe.tbl("pangolin_organization", "restrictions"), d.Placeholder(6),
			oe.tbl("pangolin_organization", "owners"), d.Placeholder(7),
		)
		if err = oe.ex.QueryRow(work, countQ, b.Ref.TenantID, b.Ref.TenantID, b.Ref.TenantID, b.Ref.TenantID, b.Ref.TenantID, b.Ref.TenantID, b.Ref.TenantID).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return ErrConflict
		}
		scopesTbl := oe.tbl("pangolin", "resource_scopes")
		insScope := d.InsertIgnoreSQL(scopesTbl, []string{"tenant_id", "scope_kind", "scope_id", "state", "version"})
		selScope := fmt.Sprintf("SELECT state,version FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s%s", scopesTbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), oe.forUpdate())
		for _, c := range bundle.Catalog {
			if _, err = oe.ex.Exec(work, insScope, c.Ref.TenantID, c.Ref.Kind, c.Ref.ID, c.State, c.Version); err != nil {
				return err
			}
			var state string
			var version int64
			if err = oe.ex.QueryRow(work, selScope, c.Ref.TenantID, c.Ref.Kind, c.Ref.ID).Scan(&state, &version); err != nil {
				return err
			}
			if state != c.State || version != c.Version {
				return ErrConflict
			}
		}
		var catalogCount int
		catCountQ := fmt.Sprintf(
			"SELECT COUNT(*) FROM %s WHERE tenant_id=%s AND scope_kind IN('org.enterprise','org.organization')",
			scopesTbl, d.Placeholder(1),
		)
		if err = oe.ex.QueryRow(work, catCountQ, b.Ref.TenantID).Scan(&catalogCount); err != nil {
			return err
		}
		if catalogCount != len(bundle.Catalog) {
			return ErrConflict
		}
		for _, e := range bundle.Enterprises {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,id,slug,state,version) VALUES(%s)", oe.tbl("pangolin_organization", "enterprises"), d.Placeholders(1, 5))
			if _, err = oe.ex.Exec(work, q, e.Ref.TenantID, e.Ref.ID, e.Slug, e.State, e.Version); err != nil {
				return err
			}
		}
		for _, o := range bundle.Organizations {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,id,enterprise_id,slug,state,version) VALUES(%s)", oe.tbl("pangolin_organization", "organizations"), d.Placeholders(1, 6))
			if _, err = oe.ex.Exec(work, q, o.Ref.TenantID, o.Ref.ID, o.EnterpriseID, o.Slug, o.State, o.Version); err != nil {
				return err
			}
		}
		for _, m := range bundle.Memberships {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,organization_id,principal_kind,principal_id,role,state,version) VALUES(%s)", oe.tbl("pangolin_organization", "organization_memberships"), d.Placeholders(1, 7))
			if _, err = oe.ex.Exec(work, q, m.TenantID, m.OrganizationID, m.Principal.Kind, m.Principal.ID, m.Role, m.State, m.Version); err != nil {
				return err
			}
		}
		for _, r := range bundle.Roles {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,enterprise_id,principal_kind,principal_id,role,state,version) VALUES(%s)", oe.tbl("pangolin_organization", "enterprise_roles"), d.Placeholders(1, 7))
			if _, err = oe.ex.Exec(work, q, r.Ref.TenantID, r.Ref.ID, r.Principal.Kind, r.Principal.ID, r.Role, r.State, r.Version); err != nil {
				return err
			}
		}
		for _, r := range bundle.Grants {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,role,state,version) VALUES(%s)", oe.tbl("pangolin_organization", "scope_grants"), d.Placeholders(1, 8))
			if _, err = oe.ex.Exec(work, q, r.Ref.TenantID, r.Ref.Kind, r.Ref.ID, r.Principal.Kind, r.Principal.ID, r.Role, r.State, r.Version); err != nil {
				return err
			}
		}
		for _, r := range bundle.Restrictions {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,action) VALUES(%s)", oe.tbl("pangolin_organization", "restrictions"), d.Placeholders(1, 4))
			if _, err = oe.ex.Exec(work, q, r.Ref.TenantID, r.Ref.Kind, r.Ref.ID, r.Action); err != nil {
				return err
			}
		}
		for _, o := range bundle.Owners {
			q := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,state) VALUES(%s)", oe.tbl("pangolin_organization", "owners"), d.Placeholders(1, 6))
			if _, err = oe.ex.Exec(work, q, o.Ref.TenantID, o.Ref.Kind, o.Ref.ID, o.Principal.Kind, o.Principal.ID, o.State); err != nil {
				return err
			}
		}
		invRefs := make([]scope.ScopeRef, 0, len(bundle.Catalog))
		for _, c := range bundle.Catalog {
			invRefs = append(invRefs, c.Ref)
		}
		_ = s.InvalidateScopeCache(work, invRefs...)
		return s.emit(work, b, b.Ref, "organization.provider.imported", 1, struct {
			Version int
			Count   int
		}{bundle.Version, len(bundle.Catalog)})
	})
}

// Reconcile compares a replacement's logical data, including governance state
// and stable IDs, with its drained source. Pending work remains in neutral
// event/job stores and is checked by the deployment inventory Port.
func Reconcile(source, restored Bundle) error {
	a, err := EncodeBundle(source)
	if err != nil {
		return err
	}
	b, err := EncodeBundle(restored)
	if err != nil {
		return err
	}
	if string(a) != string(b) {
		return errors.Join(ErrConflict, errors.New("organization migration reconciliation failed"))
	}
	return nil
}
