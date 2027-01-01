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
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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
	Clock   clock.Clock
	RLSMode dbport.RLSMode
}

func (s *Store) effectiveRLSMode() dbport.RLSMode {
	if s.RLSMode != "" {
		return s.RLSMode.Effective()
	}
	return s.Dialect.EffectiveRLSMode()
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

type sqlRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type sqlDBLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (sqlRows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowExec struct{ ex dbport.Executor }

func (e uowExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.ex.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

func (e uowExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.Query(ctx, query, args...)
}

func (e uowExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.ex.QueryRow(ctx, query, args...)
}

type stdExec struct{ db sqlDBLike }

func (e stdExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (e stdExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{Rows: rows}, nil
}

func (e stdExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (s *Store) resolveExec(ctx context.Context) (queryExec, bool, error) {
	ex, err := dbport.Current(ctx)
	if err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, false, cerr
		}
		return uowExec{ex: ex}, true, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return nil, false, err
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, false, cerr
	}
	return stdExec{db: s.DB}, false, nil
}

// readScoped runs a read on the active UOW executor, or standalone (outside a
// UOW) as described by withExec. Authorization reads made by a transport entry
// policy before Within, and the management reads of policy.Manager mounted
// without a UOW, therefore see exactly the caller's tenant under FORCE RLS.
func (s *Store) readScoped(ctx context.Context, fn func(queryExec) error) error {
	return s.withExec(ctx, false, fn)
}

// writeScoped runs a write on the active UOW executor, or standalone in one
// store-owned transaction (never pool autocommit) as described by withExec.
func (s *Store) writeScoped(ctx context.Context, fn func(queryExec) error) error {
	return s.withExec(ctx, true, fn)
}

// withExec runs fn on the active UOW executor; the UOW owns transaction, RLS
// settings and completion. Outside a UOW on PostgreSQL with a trusted binding
// (scope.Current, already admitted) it opens a short transaction, read-only
// for reads, carrying the bound scope as the transaction-local RLS settings,
// so FORCE RLS follows the binding and never the target argument. Without a
// binding no setting is applied: the application role sees no tenant rows and
// cannot write them (fail closed), while privileged deployment roles keep
// their explicit policies. Standalone writes on every engine run in one
// transaction so multi-statement operations commit atomically.
func (s *Store) withExec(ctx context.Context, write bool, fn func(queryExec) error) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		return fn(exec)
	}
	b, bound := scope.Current(ctx)
	scoped := bound && s.Dialect.Effective().Engine == dbport.EnginePostgres && s.effectiveRLSMode() == dbport.RLSEnforced
	if !write && !scoped {
		return fn(exec)
	}
	var opts *sql.TxOptions
	if !write {
		opts = &sql.TxOptions{ReadOnly: true}
	}
	//archguard:allow-raw-sql reason=infrastructure permission store standalone operation setting PostgreSQL FORCE RLS scope outside business UOW
	tx, err := s.DB.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if scoped {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('app.tenant_id',$1,true), set_config('app.scope_kind',$2,true), set_config('app.scope_id',$3,true)`, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
			return err
		}
	}
	if err := fn(stdExec{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// scopedRead is readScoped for reads that return a value.
func scopedRead[T any](ctx context.Context, s *Store, fn func(queryExec) (T, error)) (T, error) {
	var out T
	err := s.readScoped(ctx, func(exec queryExec) error {
		var err error
		out, err = fn(exec)
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

func (s *Store) now() time.Time {
	return clock.Effective(s.Clock).Now().UTC()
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

func mergeUserDecision(current, next policy.Decision) policy.Decision {
	if current == policy.Deny || next == policy.Deny {
		return policy.Deny
	}
	if current == policy.Allow || next == policy.Allow {
		return policy.Allow
	}
	return policy.Abstain
}

func isForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) && sqlState.SQLState() == "23503" {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlstate 23503") ||
		strings.Contains(msg, "violates foreign key constraint") ||
		strings.Contains(msg, "foreign key constraint failed") ||
		strings.Contains(msg, "sqlite_constraint_foreignkey") ||
		strings.Contains(msg, "error 1451") ||
		strings.Contains(msg, "error 1452") ||
		strings.Contains(msg, "a foreign key constraint fails")
}

func (s *Store) upsertGrantSQL(d dbport.Dialect) string {
	if d.Engine == dbport.EngineMySQL {
		return fmt.Sprintf(
			"INSERT INTO %s(tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at) VALUES(%s) ON DUPLICATE KEY UPDATE decision = VALUES(decision), updated_at = VALUES(updated_at)",
			s.grantsTable(), d.Placeholders(1, 8),
		)
	}
	return fmt.Sprintf(
		"INSERT INTO %s(tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at) VALUES(%s) ON CONFLICT (tenant_id, scope_kind, scope_id, provider, provider_key, permission) DO UPDATE SET decision = EXCLUDED.decision, updated_at = EXCLUDED.updated_at",
		s.grantsTable(), d.Placeholders(1, 8),
	)
}

// SetGrant inserts, updates, or deletes (when Decision == Abstain) one grant.
func (s *Store) SetGrant(ctx context.Context, g policy.Grant) error {
	if s == nil || s.DB == nil || ctx == nil {
		return policy.ErrInvalid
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
		return s.writeScoped(ctx, func(exec queryExec) error {
			_, err := exec.exec(ctx, delSQL, g.Scope.TenantID, g.Scope.Kind, g.Scope.ID, string(g.Provider), g.ProviderKey, g.Permission)
			return err
		})
	}

	ts := dbport.TimestampParam(d, s.now())
	upsertSQL := s.upsertGrantSQL(d)
	return s.writeScoped(ctx, func(exec queryExec) error {
		_, err := exec.exec(ctx, upsertSQL,
			g.Scope.TenantID, g.Scope.Kind, g.Scope.ID,
			string(g.Provider), g.ProviderKey, g.Permission, g.Decision.String(), ts,
		)
		return err
	})
}

// ListGrants lists grants matching target scope and optional provider/key filters.
func (s *Store) ListGrants(ctx context.Context, target scope.ScopeRef, provider policy.ProviderKind, providerKey string) ([]policy.Grant, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return nil, policy.ErrInvalid
	}
	if provider != "" && !provider.Valid() {
		return nil, policy.ErrInvalid
	}
	var out []policy.Grant
	err := s.readScoped(ctx, func(exec queryExec) error {
		var err error
		out, err = s.listGrantsWith(ctx, exec, target, provider, providerKey)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) listGrantsWith(ctx context.Context, exec queryExec, target scope.ScopeRef, provider policy.ProviderKind, providerKey string) ([]policy.Grant, error) {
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
	rows, err := exec.query(ctx, query, args...)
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
		if tid != target.TenantID || sk != target.Kind || sid != target.ID {
			continue
		}
		if provider != "" && policy.ProviderKind(prov) != provider {
			continue
		}
		if providerKey != "" && pkey != providerKey {
			continue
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

// ListGrantsForPermission returns all target-scope and system grants for a
// single permission in one query, implementing policy.PermissionGrantLister.
func (s *Store) ListGrantsForPermission(ctx context.Context, target scope.ScopeRef, permission string) ([]policy.Grant, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || permission == "" {
		return nil, policy.ErrInvalid
	}
	var out []policy.Grant
	err := s.readScoped(ctx, func(exec queryExec) error {
		d := s.Dialect.Effective()
		query := fmt.Sprintf(
			"SELECT tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at FROM %s WHERE permission = %s AND ((tenant_id = %s AND scope_kind = %s AND scope_id = %s) OR (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND provider = 'system' AND provider_key = 'system')) ORDER BY provider ASC, provider_key ASC",
			s.grantsTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		rows, err := exec.query(ctx, query, permission, target.TenantID, target.Kind, target.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				tid, sk, sid, prov, pkey, perm, dec string
				updatedRaw                          any
			)
			if err := rows.Scan(&tid, &sk, &sid, &prov, &pkey, &perm, &dec, &updatedRaw); err != nil {
				return err
			}
			isTarget := tid == target.TenantID && sk == target.Kind && sid == target.ID
			isSys := tid == "" && sk == "" && sid == "" && policy.ProviderKind(prov) == policy.ProviderSystem && pkey == "system"
			if perm != permission || (!isTarget && !isSys) {
				continue
			}
			decision, err := policy.ParseDecision(dec)
			if err != nil {
				return err
			}
			updatedAt, err := dbport.ParseTimestamp(updatedRaw)
			if err != nil {
				return err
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
		return rows.Err()
	})
	if err != nil {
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
	var rules policy.Rules
	err := s.readScoped(ctx, func(exec queryExec) error {
		var err error
		rules, err = s.snapshotRulesWith(ctx, exec, target, principal, roleIDs, permission)
		return err
	})
	if err != nil {
		return policy.Rules{}, err
	}
	return rules, nil
}

func (s *Store) snapshotRulesWith(ctx context.Context, exec queryExec, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (policy.Rules, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision FROM %s WHERE permission = %s AND ((tenant_id = %s AND scope_kind = %s AND scope_id = %s) OR (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND provider = 'system' AND provider_key = 'system'))",
		s.grantsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := exec.query(ctx, query, permission, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return policy.Rules{}, err
	}
	defer rows.Close()

	roleSet := make(map[string]bool, len(roleIDs))
	for _, rid := range roleIDs {
		roleSet[rid] = true
	}
	canonicalPrincipal := policy.PrincipalKey(principal)
	var rules policy.Rules
	for rows.Next() {
		var tid, sk, sid, prov, pkey, perm, dec string
		if err := rows.Scan(&tid, &sk, &sid, &prov, &pkey, &perm, &dec); err != nil {
			return policy.Rules{}, err
		}
		if perm != permission {
			continue
		}
		decision, err := policy.ParseDecision(dec)
		if err != nil {
			return policy.Rules{}, err
		}
		isTargetScope := tid == target.TenantID && sk == target.Kind && sid == target.ID
		isSystemScope := tid == "" && sk == "" && sid == ""
		switch policy.ProviderKind(prov) {
		case policy.ProviderUser:
			if !isTargetScope {
				continue
			}
			if pkey == canonicalPrincipal || (principal.Kind == "user" && pkey == principal.ID) {
				rules.User = mergeUserDecision(rules.User, decision)
			}
		case policy.ProviderRole:
			if !isTargetScope {
				continue
			}
			if roleSet[pkey] {
				rules.Roles = append(rules.Roles, decision)
			}
		case policy.ProviderTenant:
			if !isTargetScope {
				continue
			}
			if pkey == target.TenantID {
				rules.Tenant = decision
			}
		case policy.ProviderSystem:
			if isSystemScope && pkey == "system" {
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
	if err := s.writeScoped(ctx, func(exec queryExec) error {
		_, err := exec.exec(ctx, insSQL,
			r.Scope.TenantID, r.Scope.Kind, r.Scope.ID,
			r.ID, r.Name, strings.ToLower(r.Name), r.Description,
			boolParam(d, r.IsStatic), r.Version, ts, ts,
		)
		return err
	}); err != nil {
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
	r.ID = strings.TrimSpace(r.ID)
	r.Name = strings.TrimSpace(r.Name)
	var updated policy.Role
	err := s.writeScoped(ctx, func(exec queryExec) error {
		var err error
		updated, err = s.updateRoleWith(ctx, exec, r, expectedVersion)
		return err
	})
	if err != nil {
		return policy.Role{}, err
	}
	return updated, nil
}

func (s *Store) updateRoleWith(ctx context.Context, exec queryExec, r policy.Role, expectedVersion int64) (policy.Role, error) {
	existing, err := s.getRoleWith(ctx, exec, r.Scope, r.ID)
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
	affected, err := exec.exec(ctx, updSQL,
		r.Name, strings.ToLower(r.Name), r.Description, nextVersion, dbport.TimestampParam(d, now),
		r.Scope.TenantID, r.Scope.Kind, r.Scope.ID, r.ID, expectedVersion,
	)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return policy.Role{}, fmt.Errorf("%w: %w", policy.ErrConflict, err)
		}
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
	return s.deleteRoleOp(ctx, target, roleID, false)
}

// DeleteRoleCascade atomically verifies the role is non-static, deletes all
// role assignments and role grants for roleID, and deletes the role.
func (s *Store) DeleteRoleCascade(ctx context.Context, target scope.ScopeRef, roleID string) error {
	return s.deleteRoleOp(ctx, target, roleID, true)
}

func (s *Store) deleteRoleOp(ctx context.Context, target scope.ScopeRef, roleID string, cascade bool) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return policy.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.deleteRoleWith(ctx, exec, target, roleID, cascade)
	}
	return s.writeScoped(ctx, func(exec queryExec) error {
		return s.deleteRoleWith(ctx, exec, target, roleID, cascade)
	})
}

func (s *Store) deleteRoleWith(ctx context.Context, exec queryExec, target scope.ScopeRef, roleID string, cascade bool) error {
	d := s.Dialect.Effective()
	var staticRaw any
	selSQL := fmt.Sprintf(
		"SELECT is_static FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if d.Engine == dbport.EnginePostgres || d.Engine == dbport.EngineMySQL {
		selSQL += " FOR UPDATE"
	}
	if err := exec.queryRow(ctx, selSQL, target.TenantID, target.Kind, target.ID, roleID).Scan(&staticRaw); err != nil {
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

	if cascade {
		delAssignSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
			s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		if _, err := exec.exec(ctx, delAssignSQL, target.TenantID, target.Kind, target.ID, roleID); err != nil {
			return err
		}
	} else {
		var assignedCount int
		cntSQL := fmt.Sprintf(
			"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
			s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		if err := exec.queryRow(ctx, cntSQL, target.TenantID, target.Kind, target.ID, roleID).Scan(&assignedCount); err != nil {
			return err
		}
		if assignedCount > 0 {
			return policy.ErrRoleInUse
		}
	}

	delGrantsSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND provider = 'role' AND provider_key = %s",
		s.grantsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := exec.exec(ctx, delGrantsSQL, target.TenantID, target.Kind, target.ID, roleID); err != nil {
		return err
	}

	delRoleSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := exec.exec(ctx, delRoleSQL, target.TenantID, target.Kind, target.ID, roleID); err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: %w", policy.ErrRoleInUse, err)
		}
		return err
	}
	return nil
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
	return scopedRead(ctx, s, func(exec queryExec) (policy.Role, error) {
		return s.getRoleWith(ctx, exec, target, roleID)
	})
}

func (s *Store) getRoleWith(ctx context.Context, exec queryExec, target scope.ScopeRef, roleID string) (policy.Role, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	role, err := scanRole(exec.queryRow(ctx, query, target.TenantID, target.Kind, target.ID, roleID))
	if err != nil {
		return policy.Role{}, err
	}
	if role.Scope != target || role.ID != roleID {
		return policy.Role{}, policy.ErrNotFound
	}
	return role, nil
}

// GetRoleByName loads a single role by case-insensitive name inside target.
func (s *Store) GetRoleByName(ctx context.Context, target scope.ScopeRef, name string) (policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(name) == "" {
		return policy.Role{}, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) (policy.Role, error) {
		return s.getRoleByNameWith(ctx, exec, target, name)
	})
}

func (s *Store) getRoleByNameWith(ctx context.Context, exec queryExec, target scope.ScopeRef, name string) (policy.Role, error) {
	d := s.Dialect.Effective()
	norm := strings.ToLower(strings.TrimSpace(name))
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND name_norm = %s",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	role, err := scanRole(exec.queryRow(ctx, query, target.TenantID, target.Kind, target.ID, norm))
	if err != nil {
		return policy.Role{}, err
	}
	if role.Scope != target || strings.ToLower(strings.TrimSpace(role.Name)) != norm {
		return policy.Role{}, policy.ErrNotFound
	}
	return role, nil
}

// ListRoles lists all roles inside target sorted by Name, ID.
func (s *Store) ListRoles(ctx context.Context, target scope.ScopeRef) ([]policy.Role, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil {
		return nil, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) ([]policy.Role, error) {
		return s.listRolesWith(ctx, exec, target)
	})
}

func (s *Store) listRolesWith(ctx context.Context, exec queryExec, target scope.ScopeRef) ([]policy.Role, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY name ASC, role_id ASC",
		s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := exec.query(ctx, query, target.TenantID, target.Kind, target.ID)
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
		if r.Scope != target {
			continue
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) assignRoleSQL(d dbport.Dialect) string {
	if d.Engine == dbport.EngineMySQL {
		return fmt.Sprintf(
			"INSERT INTO %s(tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin, assigned_at) VALUES(%s)",
			s.assignmentsTable(), d.Placeholders(1, 8),
		)
	}
	return fmt.Sprintf(
		"INSERT INTO %s(tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin, assigned_at) VALUES(%s) ON CONFLICT (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin) DO NOTHING",
		s.assignmentsTable(), d.Placeholders(1, 8),
	)
}

// AssignRole idempotently assigns a role to a principal in the same exact scope
// under a.Origin (defaulting to policy.OriginManual when empty).
func (s *Store) AssignRole(ctx context.Context, a policy.RoleAssignment) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(a.Scope) != nil || strings.TrimSpace(a.RoleID) == "" || a.Principal.ID == "" || (a.Principal.Kind != "user" && a.Principal.Kind != "service") {
		return policy.ErrInvalid
	}
	origin, err := policy.NormalizeOrigin(a.Origin)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	query := s.assignRoleSQL(d)
	err = s.writeScoped(ctx, func(exec queryExec) error {
		if _, err := s.getRoleWith(ctx, exec, a.Scope, a.RoleID); err != nil {
			return err
		}
		_, err := exec.exec(ctx, query,
			a.Scope.TenantID, a.Scope.Kind, a.Scope.ID,
			a.Principal.Kind, a.Principal.ID, a.RoleID, origin,
			dbport.TimestampParam(d, s.now()),
		)
		if err != nil && d.Engine == dbport.EngineMySQL && dbport.IsUniqueViolation(err) {
			return nil
		}
		return err
	})
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: %w", policy.ErrNotFound, err)
		}
		return err
	}
	return nil
}

// UnassignRole removes a manual role assignment from a principal.
func (s *Store) UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error {
	return s.UnassignRoleByOrigin(ctx, target, principal, roleID, policy.OriginManual)
}

// UnassignRoleByOrigin removes a role assignment belonging exclusively to origin
// without disturbing assignments owned by other origins.
func (s *Store) UnassignRoleByOrigin(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID, origin string) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" || principal.ID == "" {
		return policy.ErrInvalid
	}
	normOrigin, err := policy.NormalizeOrigin(origin)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND role_id = %s AND origin = %s",
		s.assignmentsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	return s.writeScoped(ctx, func(exec queryExec) error {
		_, err := exec.exec(ctx, query, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID, roleID, normOrigin)
		return err
	})
}

// SyncOriginRoles atomically replaces all role assignments owned by origin for
// (target, principal) with desiredRoleIDs while leaving all other origins untouched.
func (s *Store) SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desiredRoleIDs []string) error {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return policy.ErrInvalid
	}
	normOrigin := strings.TrimSpace(origin)
	if normOrigin == "" || len(normOrigin) > policy.MaxOriginLength {
		return policy.ErrInvalid
	}
	seen := make(map[string]struct{}, len(desiredRoleIDs))
	desired := make([]string, 0, len(desiredRoleIDs))
	for _, rid := range desiredRoleIDs {
		rid = strings.TrimSpace(rid)
		if rid == "" {
			return policy.ErrInvalid
		}
		if _, dup := seen[rid]; !dup {
			seen[rid] = struct{}{}
			desired = append(desired, rid)
		}
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		if err := s.syncOriginRolesWith(ctx, exec, target, principal, normOrigin, desired); err != nil {
			if sc, ok := uow.Current(ctx); ok {
				if markErr := sc.SetRollbackOnly(err); markErr != nil {
					err = errors.Join(err, markErr)
				}
			}
			return err
		}
		return nil
	}
	return s.writeScoped(ctx, func(exec queryExec) error {
		return s.syncOriginRolesWith(ctx, exec, target, principal, normOrigin, desired)
	})
}

func (s *Store) syncOriginRolesWith(ctx context.Context, exec queryExec, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desired []string) error {
	d := s.Dialect.Effective()
	// Serialize the set even before its first assignment exists. Locking only
	// assignment rows provides no stable lock for an empty origin on PostgreSQL.
	lockTable := d.Table("pangolin_security", "role_origin_locks")
	lockArgs := []any{target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID, origin}
	qLock := fmt.Sprintf("INSERT INTO %s(tenant_id,scope_kind,scope_id,principal_kind,principal_id,origin) VALUES(%s)", lockTable, d.Placeholders(1, 6))
	if d.Engine == dbport.EngineMySQL {
		qLock += " ON DUPLICATE KEY UPDATE origin=VALUES(origin)"
	} else {
		qLock += " ON CONFLICT DO NOTHING"
	}
	if _, err := exec.exec(ctx, qLock, lockArgs...); err != nil {
		return err
	}
	if d.Engine != dbport.EngineSQLite {
		qLock = fmt.Sprintf("SELECT origin FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND origin=%s FOR UPDATE", lockTable, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6))
		var locked string
		if err := exec.queryRow(ctx, qLock, lockArgs...).Scan(&locked); err != nil {
			return err
		}
	}
	// Verify all desired roles exist first so failure never leaves partial mutations.
	for _, rid := range desired {
		qRole := fmt.Sprintf(
			"SELECT role_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s",
			s.rolesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		var foundID string
		if err := exec.queryRow(ctx, qRole, target.TenantID, target.Kind, target.ID, rid).Scan(&foundID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return policy.ErrNotFound
			}
			return err
		}
	}

	// Lock existing rows for this origin and apply a minimal diff so unchanged
	// assignments preserve their original assigned_at timestamp and concurrent
	// logins avoid MySQL InnoDB gap-lock deadlocks from DELETE-all + INSERT-all.
	selSQL := fmt.Sprintf(
		"SELECT role_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND origin = %s",
		s.assignmentsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	if d.Engine != dbport.EngineSQLite {
		selSQL += " FOR UPDATE"
	}
	rows, err := exec.query(ctx, selSQL, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID, origin)
	if err != nil {
		return err
	}
	current := make(map[string]bool)
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			rows.Close()
			return err
		}
		current[rid] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	desiredSet := make(map[string]bool, len(desired))
	for _, rid := range desired {
		desiredSet[rid] = true
	}

	var toRemove []string
	for rid := range current {
		if !desiredSet[rid] {
			toRemove = append(toRemove, rid)
		}
	}
	slices.Sort(toRemove)
	if len(toRemove) > 0 {
		delSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND role_id = %s AND origin = %s",
			s.assignmentsTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		)
		for _, rid := range toRemove {
			if _, err := exec.exec(ctx, delSQL, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID, rid, origin); err != nil {
				return err
			}
		}
	}

	insSQL := s.assignRoleSQL(d)
	ts := dbport.TimestampParam(d, s.now())
	for _, rid := range desired {
		if current[rid] {
			continue
		}
		if _, err := exec.exec(ctx, insSQL,
			target.TenantID, target.Kind, target.ID,
			principal.Kind, principal.ID, rid, origin, ts,
		); err != nil {
			if d.Engine == dbport.EngineMySQL && dbport.IsUniqueViolation(err) {
				continue
			}
			if isForeignKeyViolation(err) {
				return fmt.Errorf("%w: %w", policy.ErrNotFound, err)
			}
			return err
		}
	}
	return nil
}

// PrincipalRoleIDs returns all distinct role IDs assigned to principal inside
// target across all active assignment origins.
func (s *Store) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return nil, policy.ErrInvalid
	}
	var out []string
	err := s.readScoped(ctx, func(exec queryExec) error {
		var err error
		out, err = s.principalRoleIDsWith(ctx, exec, target, principal)
		return err
	})
	return out, err
}

func (s *Store) principalRoleIDsWith(ctx context.Context, exec queryExec, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT DISTINCT tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s ORDER BY role_id ASC",
		s.assignmentsTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := exec.query(ctx, query, target.TenantID, target.Kind, target.ID, principal.Kind, principal.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var tid, sk, sid, pk, pid, rid string
		if err := rows.Scan(&tid, &sk, &sid, &pk, &pid, &rid); err != nil {
			return nil, err
		}
		if tid != target.TenantID || sk != target.Kind || sid != target.ID || pk != principal.Kind || pid != principal.ID {
			continue
		}
		out = append(out, rid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RoleHolderCounts returns the number of distinct assigned principals per role
// ID inside target in a single GROUP BY query across all origins.
func (s *Store) RoleHolderCounts(ctx context.Context, target scope.ScopeRef) (map[string]int, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil {
		return nil, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) (map[string]int, error) {
		return s.roleHolderCountsWith(ctx, exec, target)
	})
}

func (s *Store) roleHolderCountsWith(ctx context.Context, exec queryExec, target scope.ScopeRef) (map[string]int, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT role_id, COUNT(*) FROM (SELECT DISTINCT role_id, principal_kind, principal_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s) AS distinct_holders GROUP BY role_id",
		s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := exec.query(ctx, query, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var rid string
		var cnt int
		if err := rows.Scan(&rid, &cnt); err != nil {
			return nil, err
		}
		counts[rid] = cnt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

// RoleHolders returns all distinct principals assigned to roleID inside target,
// ordered by principal_kind, principal_id.
func (s *Store) RoleHolders(ctx context.Context, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return nil, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) ([]scope.PrincipalRef, error) {
		return s.roleHoldersWith(ctx, exec, target, roleID)
	})
}

func (s *Store) roleHoldersWith(ctx context.Context, exec queryExec, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT DISTINCT principal_kind, principal_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND role_id = %s ORDER BY principal_kind ASC, principal_id ASC",
		s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := exec.query(ctx, query, target.TenantID, target.Kind, target.ID, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scope.PrincipalRef
	for rows.Next() {
		var p scope.PrincipalRef
		if err := rows.Scan(&p.Kind, &p.ID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListRoleAssignments returns all role assignments (including Origin) inside
// target ordered by role_id, principal_kind, principal_id, origin.
func (s *Store) ListRoleAssignments(ctx context.Context, target scope.ScopeRef) ([]policy.RoleAssignment, error) {
	if s == nil || s.DB == nil || ctx == nil || scope.Validate(target) != nil {
		return nil, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) ([]policy.RoleAssignment, error) {
		return s.listRoleAssignmentsWith(ctx, exec, target)
	})
}

func (s *Store) listRoleAssignmentsWith(ctx context.Context, exec queryExec, target scope.ScopeRef) ([]policy.RoleAssignment, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin, assigned_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY role_id ASC, principal_kind ASC, principal_id ASC, origin ASC",
		s.assignmentsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := exec.query(ctx, query, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.RoleAssignment
	for rows.Next() {
		var (
			tid, sk, sid, pk, pid, rid, orig string
			assignedRaw                      any
		)
		if err := rows.Scan(&tid, &sk, &sid, &pk, &pid, &rid, &orig, &assignedRaw); err != nil {
			return nil, err
		}
		at, err := dbport.ParseTimestamp(assignedRaw)
		if err != nil {
			return nil, err
		}
		if tid != target.TenantID || sk != target.Kind || sid != target.ID {
			continue
		}
		out = append(out, policy.RoleAssignment{
			Scope:      scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid},
			Principal:  scope.PrincipalRef{Kind: pk, ID: pid},
			RoleID:     rid,
			Origin:     orig,
			AssignedAt: at,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListRolesPage pages scope roles in SQL under scopedRead (preserving FORCE RLS)
// ordered by (name ASC, role_id ASC).
func (s *Store) ListRolesPage(ctx context.Context, q policy.RolePageQuery) ([]policy.Role, int64, error) {
	if s == nil || s.DB == nil || ctx == nil || q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, policy.ErrInvalid
	}
	type pageRes struct {
		items []policy.Role
		total int64
	}
	res, err := scopedRead(ctx, s, func(exec queryExec) (pageRes, error) {
		d := s.Dialect.Effective()
		wb := dbport.NewWhereBuilder(d, "")
		wb.Eq("tenant_id", q.Target.TenantID).Eq("scope_kind", q.Target.Kind).Eq("scope_id", q.Target.ID)
		countWhere, countArgs, err := wb.Build()
		if err != nil {
			return pageRes{}, err
		}
		var total int64
		if err := exec.queryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.rolesTable(), countWhere), countArgs...).Scan(&total); err != nil {
			return pageRes{}, err
		}
		if q.After != nil {
			wb.KeysetAfter(
				dbport.KeysetBound{Field: "name", Desc: false, Value: q.After.Name},
				dbport.KeysetBound{Field: "role_id", Desc: false, Value: q.After.ID},
			)
		}
		whereSQL, args, err := wb.Build()
		if err != nil {
			return pageRes{}, err
		}
		query := fmt.Sprintf(
			"SELECT tenant_id, scope_kind, scope_id, role_id, name, description, is_static, version, created_at, updated_at FROM %s WHERE %s ORDER BY name ASC, role_id ASC LIMIT %s",
			s.rolesTable(), whereSQL, d.Placeholder(len(args)+1),
		)
		args = append(args, q.Limit)
		if q.Offset > 0 {
			query += " OFFSET " + d.Placeholder(len(args)+1)
			args = append(args, q.Offset)
		}
		rows, err := exec.query(ctx, query, args...)
		if err != nil {
			return pageRes{}, err
		}
		defer rows.Close()
		out := make([]policy.Role, 0, q.Limit)
		for rows.Next() {
			r, err := scanRole(rows)
			if err != nil {
				return pageRes{}, err
			}
			if r.Scope == q.Target {
				out = append(out, r)
			}
		}
		if err := rows.Err(); err != nil {
			return pageRes{}, err
		}
		return pageRes{items: out, total: total}, nil
	})
	return res.items, res.total, err
}

// ListRoleAssignmentsPage pages scope role assignments in SQL under scopedRead
// ordered by (role_id ASC, principal_kind ASC, principal_id ASC, origin ASC).
func (s *Store) ListRoleAssignmentsPage(ctx context.Context, q policy.RoleAssignmentPageQuery) ([]policy.RoleAssignment, int64, error) {
	if s == nil || s.DB == nil || ctx == nil || q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, policy.ErrInvalid
	}
	type pageRes struct {
		items []policy.RoleAssignment
		total int64
	}
	res, err := scopedRead(ctx, s, func(exec queryExec) (pageRes, error) {
		d := s.Dialect.Effective()
		wb := dbport.NewWhereBuilder(d, "")
		wb.Eq("tenant_id", q.Target.TenantID).Eq("scope_kind", q.Target.Kind).Eq("scope_id", q.Target.ID)
		countWhere, countArgs, err := wb.Build()
		if err != nil {
			return pageRes{}, err
		}
		var total int64
		if err := exec.queryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.assignmentsTable(), countWhere), countArgs...).Scan(&total); err != nil {
			return pageRes{}, err
		}
		if q.After != nil {
			wb.KeysetAfter(
				dbport.KeysetBound{Field: "role_id", Desc: false, Value: q.After.RoleID},
				dbport.KeysetBound{Field: "principal_kind", Desc: false, Value: q.After.PrincipalKind},
				dbport.KeysetBound{Field: "principal_id", Desc: false, Value: q.After.PrincipalID},
				dbport.KeysetBound{Field: "origin", Desc: false, Value: q.After.Origin},
			)
		}
		whereSQL, args, err := wb.Build()
		if err != nil {
			return pageRes{}, err
		}
		query := fmt.Sprintf(
			"SELECT tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin, assigned_at FROM %s WHERE %s ORDER BY role_id ASC, principal_kind ASC, principal_id ASC, origin ASC LIMIT %s",
			s.assignmentsTable(), whereSQL, d.Placeholder(len(args)+1),
		)
		args = append(args, q.Limit)
		if q.Offset > 0 {
			query += " OFFSET " + d.Placeholder(len(args)+1)
			args = append(args, q.Offset)
		}
		rows, err := exec.query(ctx, query, args...)
		if err != nil {
			return pageRes{}, err
		}
		defer rows.Close()
		out := make([]policy.RoleAssignment, 0, q.Limit)
		for rows.Next() {
			var (
				tid, sk, sid, pk, pid, rid, orig string
				assignedRaw                      any
			)
			if err := rows.Scan(&tid, &sk, &sid, &pk, &pid, &rid, &orig, &assignedRaw); err != nil {
				return pageRes{}, err
			}
			at, err := dbport.ParseTimestamp(assignedRaw)
			if err != nil {
				return pageRes{}, err
			}
			if tid == q.Target.TenantID && sk == q.Target.Kind && sid == q.Target.ID {
				out = append(out, policy.RoleAssignment{
					Scope:      scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid},
					Principal:  scope.PrincipalRef{Kind: pk, ID: pid},
					RoleID:     rid,
					Origin:     orig,
					AssignedAt: at,
				})
			}
		}
		if err := rows.Err(); err != nil {
			return pageRes{}, err
		}
		return pageRes{items: out, total: total}, nil
	})
	return res.items, res.total, err
}

var (
	_ policy.GrantStore      = (*Store)(nil)
	_ policy.PagedGrantStore = (*Store)(nil)
)
