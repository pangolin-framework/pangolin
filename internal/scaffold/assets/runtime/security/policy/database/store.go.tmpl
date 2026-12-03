// Package database implements a driver-neutral persistent policy.GrantStore
// across PostgreSQL, MySQL, and SQLite for custom roles, principal-role
// assignments, and multi-provider permission grants.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the permission/role SQL migrations rooted at the SQL
// files for engine (PostgreSQL, MySQL, or SQLite).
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

// Store persists roles, assignments, and grants in PostgreSQL, MySQL, or SQLite.
// Composition owns closing DB.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   func() time.Time
}

// NewStore constructs a driver-neutral persistent GrantStore.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", policy.ErrInvalid)
	}
	return &Store{
		DB:      db,
		Dialect: dialect.Effective(),
	}, nil
}

func (s *Store) now() time.Time {
	if s.Clock != nil {
		return s.Clock().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) rolesTable() string {
	return s.Dialect.Effective().Table("pangolin_security", "roles")
}

func (s *Store) assignmentsTable() string {
	return s.Dialect.Effective().Table("pangolin_security", "role_assignments")
}

func (s *Store) grantsTable() string {
	return s.Dialect.Effective().Table("pangolin_security", "permission_grants")
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Effective().Engine == dbport.EnginePostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

// SetGrant inserts, updates, or deletes (when Decision == Abstain) one grant.
func (s *Store) SetGrant(ctx context.Context, g policy.Grant) error {
	if s == nil || s.DB == nil || ctx == nil {
		return policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := policy.ValidateGrant(g); err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if g.Decision == policy.Abstain {
		delSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND provider = %s AND provider_key = %s AND permission = %s",
			s.grantsTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		_, err := s.DB.ExecContext(ctx, delSQL, g.Scope.TenantID, g.Scope.Kind, g.Scope.ID, string(g.Provider), g.ProviderKey, g.Permission)
		return err
	}

	now := s.now()
	ts := dbport.TimestampParam(d, now)
	//archguard:allow-raw-sql reason=infrastructure permission grant upsert outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updSQL := fmt.Sprintf(
		"UPDATE %s SET decision = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND provider = %s AND provider_key = %s AND permission = %s",
		s.grantsTable(),
		d.Placeholder(1), d.Placeholder(2),
		d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := tx.ExecContext(ctx, updSQL, g.Decision.String(), ts, g.Scope.TenantID, g.Scope.Kind, g.Scope.ID, string(g.Provider), g.ProviderKey, g.Permission)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		insSQL := fmt.Sprintf(
			"INSERT INTO %s(tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at) VALUES(%s)",
			s.grantsTable(), d.Placeholders(1, 8),
		)
		if _, err := tx.ExecContext(ctx, insSQL, g.Scope.TenantID, g.Scope.Kind, g.Scope.ID, string(g.Provider), g.ProviderKey, g.Permission, g.Decision.String(), ts); err != nil {
			if !dbport.IsUniqueViolation(err) {
				return err
			}
			// Row already existed with identical decision (MySQL RowsAffected == 0).
			if _, updErr := tx.ExecContext(ctx, updSQL, g.Decision.String(), ts, g.Scope.TenantID, g.Scope.Kind, g.Scope.ID, string(g.Provider), g.ProviderKey, g.Permission); updErr != nil {
				return updErr
			}
		}
	}
	return tx.Commit()
}

// ListGrants lists grants matching target scope and optional provider/key filters.
func (s *Store) ListGrants(ctx context.Context, target scope.ScopeRef, provider policy.ProviderKind, providerKey string) ([]policy.Grant, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return nil, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider != "" && !provider.Valid() {
		return nil, policy.ErrInvalid
	}
	d := s.Dialect.Effective()
	var conds []string
	args := []any{target.TenantID, target.Kind, target.ID}
	conds = append(conds,
		fmt.Sprintf("tenant_id = %s", d.Placeholder(1)),
		fmt.Sprintf("scope_kind = %s", d.Placeholder(2)),
		fmt.Sprintf("scope_id = %s", d.Placeholder(3)),
	)
	idx := 4
	if provider != "" {
		conds = append(conds, fmt.Sprintf("provider = %s", d.Placeholder(idx)))
		args = append(args, string(provider))
		idx++
	}
	if providerKey != "" {
		conds = append(conds, fmt.Sprintf("provider_key = %s", d.Placeholder(idx)))
		args = append(args, providerKey)
	}
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at FROM %s WHERE %s ORDER BY provider ASC, provider_key ASC, permission ASC",
		s.grantsTable(), strings.Join(conds, " AND "),
	)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.Grant
	for rows.Next() {
		var (
			tid, sk, sid, prov, pkey, perm, dec string
			updatedRaw                          any
		)
		if err := rows.Scan(&tid, &sk, &sid, &prov, &pkey, &perm, &dec, &updatedRaw); err != nil {
			return nil, err
		}
		decision, err := policy.ParseDecision(dec)
		if err != nil {
			return nil, err
		}
		updatedAt, err := dbport.ParseTimestamp(updatedRaw)
		if err != nil {
			return nil, err
		}
		out = append(out, policy.Grant{
			Scope:       scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid},
			Provider:    policy.ProviderKind(prov),
			ProviderKey: pkey,
			Permission:  perm,
			Decision:    decision,
			UpdatedAt:   updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SnapshotRules loads the authoritative decision snapshot across user, role,
// tenant, and system layers for one exact scope and permission.
func (s *Store) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (policy.Rules, error) {
	if s == nil || s.DB == nil || ctx == nil || permission == "" || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return policy.Rules{}, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return policy.Rules{}, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, provider, provider_key, decision FROM %s WHERE permission = %s AND ((tenant_id = %s AND scope_kind = %s AND scope_id = %s) OR (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND provider = 'system' AND provider_key = 'system'))",
		s.grantsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := s.DB.QueryContext(ctx, query, permission, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return policy.Rules{}, err
	}
	defer rows.Close()

	roleSet := make(map[string]bool, len(roleIDs))
	for _, rid := range roleIDs {
		roleSet[rid] = true
	}
	canonicalPrincipal := policy.PrincipalKey(principal)
	var (
		rules           policy.Rules
		hasCanonicalUsr bool
	)
	for rows.Next() {
		var tid, sk, sid, prov, pkey, dec string
		if err := rows.Scan(&tid, &sk, &sid, &prov, &pkey, &dec); err != nil {
			return policy.Rules{}, err
		}
		decision, err := policy.ParseDecision(dec)
		if err != nil {
			return policy.Rules{}, err
		}
		switch policy.ProviderKind(prov) {
		case policy.ProviderUser:
			if pkey == canonicalPrincipal {
				rules.User = decision
				hasCanonicalUsr = true
			} else if pkey == principal.ID && !hasCanonicalUsr {
				rules.User = decision
			}
		case policy.ProviderRole:
			if roleSet[pkey] {
				rules.Roles = append(rules.Roles, decision)
			}
		case policy.ProviderTenant:
			if pkey == target.TenantID {
				rules.Tenant = decision
			}
		case policy.ProviderSystem:
			if tid == "" && sk == "" && sid == "" && pkey == "system" {
				rules.System = decision
			}
		}
	}
	if err := rows.Err(); err != nil {
		return policy.Rules{}, err
	}
	return rules, nil
}

// CreateRole persists a new role starting at Version 1.
func (s *Store) CreateRole(ctx context.Context, r policy.Role) (policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(r.Scope) != nil || strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Name) == "" {
		return policy.Role{}, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return policy.Role{}, err
	}
	r.ID = strings.TrimSpace(r.ID)
	r.Name = strings.TrimSpace(r.Name)
	now := s.now()
	r.Version = 1
	r.CreatedAt = now
	r.UpdatedAt = now
	d := s.Dialect.Effective()
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(tenant_id, scope_kind, scope_id, role_id, name, name_norm, description, is_static, version, created_at, updated_at) VALUES(%s)",
		s.rolesTable(), d.Placeholders(1, 11),
	)
	ts := dbport.TimestampParam(d, now)
	if _, err := s.DB.ExecContext(ctx, insSQL,
		r.Scope.TenantID, r.Scope.Kind, r.Scope.ID,
		r.ID, r.Name, strings.ToLower(r.Name), r.Description,
		boolParam(d, r.IsStatic), r.Version, ts, ts,
	); err != nil {
		if dbport.IsUniqueViolation(err) {
			return policy.Role{}, fmt.Errorf("%w: %w", policy.ErrConflict, err)
		}
		return policy.Role{}, err
	}
	return r, nil
}

// UpdateRole updates a role's name and description using optimistic locking.
func (s *Store) UpdateRole(ctx context.Context, r policy.Role, expectedVersion int64) (policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(r.Scope) != nil || strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Name) == "" || expectedVersion <= 0 {
		return policy.Role{}, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return policy.Role{}, err
	}
	r.ID = strings.TrimSpace(r.ID)
	r.Name = strings.TrimSpace(r.Name)
	existing, err := s.GetRole(ctx, r.Scope, r.ID)
	if err != nil {
		return policy.Role{}, err
	}
	if existing.IsStatic && existing.Name != r.Name {
		return policy.Role{}, policy.ErrStaticRole
	}
	if existing.Version != expectedVersion {
		return policy.Role{}, fmt.Errorf("%w: expected version %d, actual %d", policy.ErrConflict, expectedVersion, existing.Version)
	}
	now := s.now()
	nextVersion := expectedVersion + 1
	d := s.Dialect.Effective()
	updSQL := fmt.Sprintf(
		"UPDATE %s SET name = %s, name_norm = %s, description = %s, version = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s AND version = %s",
		s.rolesTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
	)
	res, err := s.DB.ExecContext(ctx, updSQL,
		r.Name, strings.ToLower(r.Name), r.Description, nextVersion, dbport.TimestampParam(d, now),
		r.Scope.TenantID, r.Scope.Kind, r.Scope.ID, r.ID, expectedVersion,
	)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return policy.Role{}, fmt.Errorf("%w: %w", policy.ErrConflict, err)
		}
		return policy.Role{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return policy.Role{}, err
	}
	if affected == 0 {
		return policy.Role{}, policy.ErrConflict
	}
	existing.Name = r.Name
	existing.Description = r.Description
	existing.Version = nextVersion
	existing.UpdatedAt = now
	return existing, nil
}

// DeleteRole atomically verifies the role is non-static and unassigned, removes
// its role grants, and deletes the role.
func (s *Store) DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure permission store atomic role deletion outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var staticRaw any
	selSQL := fmt.Sprintf(
		"SELECT is_static FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if err := tx.QueryRowContext(ctx, selSQL, target.TenantID, target.Kind, target.ID, roleID).Scan(&staticRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return policy.ErrNotFound
		}
		return err
	}
	isStatic, err := dbport.ParseBool(staticRaw)
	if err != nil {
		return err
	}
	if isStatic {
		return policy.ErrStaticRole
	}

	var assignedCount int
	cntSQL := fmt.Sprintf(
		"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if err := tx.QueryRowContext(ctx, cntSQL, target.TenantID, target.Kind, target.ID, roleID).Scan(&assignedCount); err != nil {
		return err
	}
	if assignedCount > 0 {
		return policy.ErrRoleInUse
	}

	delGrantsSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND provider = 'role' AND provider_key = %s",
		s.grantsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := tx.ExecContext(ctx, delGrantsSQL, target.TenantID, target.Kind, target.ID, roleID); err != nil {
		return err
	}

	delRoleSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := tx.ExecContext(ctx, delRoleSQL, target.TenantID, target.Kind, target.ID, roleID); err != nil {
		return err
	}
	return tx.Commit()
}

func scanRole(scanner interface{ Scan(...any) error }) (policy.Role, error) {
	var (
		tid, sk, sid, rid, name, desc string
		staticRaw                     any
		version                       int64
		createdRaw, updatedRaw        any
	)
	if err := scanner.Scan(&tid, &sk, &sid, &rid, &name, &desc, &staticRaw, &version, &createdRaw, &updatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return policy.Role{}, policy.ErrNotFound
		}
		return policy.Role{}, err
	}
	isStatic, err := dbport.ParseBool(staticRaw)
	if err != nil {
		return policy.Role{}, err
	}
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return policy.Role{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return policy.Role{}, err
	}
	return policy.Role{
		Scope:       scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid},
		ID:          rid,
		Name:        name,
		Description: desc,
		IsStatic:    isStatic,
		Version:     version,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}, nil
}

// GetRole loads a single role by (target, roleID).
func (s *Store) GetRole(ctx context.Context, target scope.ScopeRef, roleID string) (policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return policy.Role{}, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return policy.Role{}, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	return scanRole(s.DB.QueryRowContext(ctx, query, target.TenantID, target.Kind, target.ID, roleID))
}

// ListRoles lists all roles inside target sorted by Name, ID.
func (s *Store) ListRoles(ctx context.Context, target scope.ScopeRef) ([]policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil {
		return nil, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY name ASC, role_id ASC",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.DB.QueryContext(ctx, query, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.Role
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AssignRole idempotently assigns a role to a principal in the same exact scope.
func (s *Store) AssignRole(ctx context.Context, a policy.RoleAssignment) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(a.Scope) != nil || strings.TrimSpace(a.RoleID) == "" || a.Principal.ID == "" || (a.Principal.Kind != "user" && a.Principal.Kind != "service") {
		return policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := s.GetRole(ctx, a.Scope, a.RoleID); err != nil {
		return err
	}
	d := s.Dialect.Effective()
	cols := []string{"tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id", "role_id", "assigned_at"}
	query := d.InsertIgnoreSQL(s.assignmentsTable(), cols)
	_, err := s.DB.ExecContext(ctx, query,
		a.Scope.TenantID, a.Scope.Kind, a.Scope.ID,
		a.Principal.Kind, a.Principal.ID, a.RoleID,
		dbport.TimestampParam(d, s.now()),
	)
	return err
}

// UnassignRole removes a role assignment from a principal.
func (s *Store) UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" || principal.ID == "" {
		return policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND role_id = %s",
		s.assignmentsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	_, err := s.DB.ExecContext(ctx, query, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID, roleID)
	return err
}

// PrincipalRoleIDs returns all role IDs assigned to principal inside target.
func (s *Store) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return nil, policy.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT role_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s ORDER BY role_id ASC",
		s.assignmentsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := s.DB.QueryContext(ctx, query, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			return nil, err
		}
		out = append(out, rid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

var _ policy.GrantStore = (*Store)(nil)
