package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func (s *Store) roleTemplatesTable() string {
	return s.Dialect.Effective().Table("pangolin_security", "role_templates")
}

func (s *Store) roleTemplateGrantsTable() string {
	return s.Dialect.Effective().Table("pangolin_security", "role_template_grants")
}

// CreateRoleTemplate persists a new scope-kind role template starting at Version 1.
func (s *Store) CreateRoleTemplate(ctx context.Context, tpl policy.RoleTemplate) (policy.RoleTemplate, error) {
	if err := policy.CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return policy.RoleTemplate{}, err
	}
	if s == nil || s.DB == nil {
		return policy.RoleTemplate{}, policy.ErrInvalid
	}
	if err := policy.ValidateRoleTemplate(tpl); err != nil {
		return policy.RoleTemplate{}, err
	}
	tpl.ID = strings.TrimSpace(tpl.ID)
	tpl.Name = strings.TrimSpace(tpl.Name)
	tpl.NameNorm = strings.ToLower(tpl.Name)
	now := s.now()
	tpl.Version = 1
	tpl.CreatedAt = now
	tpl.UpdatedAt = now
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now)
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(tenant_id, target_scope_kind, role_id, name, name_norm, description, is_static, version, created_at, updated_at) VALUES(%s)",
		s.roleTemplatesTable(), d.Placeholders(1, 10),
	)
	if err := s.writeScoped(ctx, func(exec queryExec) error {
		_, err := exec.exec(ctx, insSQL,
			tpl.TenantID, tpl.TargetScopeKind, tpl.ID,
			tpl.Name, tpl.NameNorm, tpl.Description,
			boolParam(d, tpl.IsStatic), tpl.Version, ts, ts,
		)
		return err
	}); err != nil {
		if dbport.IsUniqueViolation(err) {
			return policy.RoleTemplate{}, fmt.Errorf("%w: %w", policy.ErrConflict, err)
		}
		return policy.RoleTemplate{}, err
	}
	return tpl, nil
}

// UpdateRoleTemplate updates a role template using optimistic concurrency control.
func (s *Store) UpdateRoleTemplate(ctx context.Context, tpl policy.RoleTemplate, expectedVersion int64) (policy.RoleTemplate, error) {
	if err := policy.CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return policy.RoleTemplate{}, err
	}
	if s == nil || s.DB == nil || expectedVersion <= 0 {
		return policy.RoleTemplate{}, policy.ErrInvalid
	}
	if err := policy.ValidateRoleTemplate(tpl); err != nil {
		return policy.RoleTemplate{}, err
	}
	tpl.ID = strings.TrimSpace(tpl.ID)
	tpl.Name = strings.TrimSpace(tpl.Name)
	tpl.NameNorm = strings.ToLower(tpl.Name)
	var updated policy.RoleTemplate
	err := s.writeScoped(ctx, func(exec queryExec) error {
		existing, gerr := s.getRoleTemplateWith(ctx, exec, tpl.TenantID, tpl.TargetScopeKind, tpl.ID)
		if gerr != nil {
			return gerr
		}
		if existing.IsStatic && existing.Name != tpl.Name {
			return policy.ErrStaticRole
		}
		if existing.Version != expectedVersion {
			return fmt.Errorf("%w: expected version %d, actual %d", policy.ErrConflict, expectedVersion, existing.Version)
		}
		d := s.Dialect.Effective()
		now := s.now()
		updSQL := fmt.Sprintf(
			"UPDATE %s SET name = %s, name_norm = %s, description = %s, version = version + 1, updated_at = %s WHERE tenant_id = %s AND target_scope_kind = %s AND role_id = %s AND version = %s",
			s.roleTemplatesTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		)
		affected, uerr := exec.exec(ctx, updSQL,
			tpl.Name, tpl.NameNorm, tpl.Description, dbport.TimestampParam(d, now),
			tpl.TenantID, tpl.TargetScopeKind, tpl.ID, expectedVersion,
		)
		if uerr != nil {
			if dbport.IsUniqueViolation(uerr) {
				return fmt.Errorf("%w: %w", policy.ErrConflict, uerr)
			}
			return uerr
		}
		if affected == 0 {
			return policy.ErrConflict
		}
		existing.Name = tpl.Name
		existing.NameNorm = tpl.NameNorm
		existing.Description = tpl.Description
		existing.Version = expectedVersion + 1
		existing.UpdatedAt = now
		updated = existing
		return nil
	})
	if err != nil {
		return policy.RoleTemplate{}, err
	}
	return updated, nil
}

// DeleteRoleTemplate removes a non-static role template and its grants atomically.
func (s *Store) DeleteRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) error {
	if err := policy.CheckTemplateAccess(ctx, tenantID, true); err != nil {
		return err
	}
	if s == nil || s.DB == nil || policy.ValidateTemplateTenant(tenantID) != nil || policy.ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(roleID) == "" {
		return policy.ErrInvalid
	}
	roleID = strings.TrimSpace(roleID)
	return s.writeScoped(ctx, func(exec queryExec) error {
		existing, err := s.getRoleTemplateWith(ctx, exec, tenantID, targetScopeKind, roleID)
		if err != nil {
			return err
		}
		if existing.IsStatic {
			return policy.ErrStaticRole
		}
		d := s.Dialect.Effective()
		delGrantsSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE tenant_id = %s AND target_scope_kind = %s AND role_id = %s",
			s.roleTemplateGrantsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		if _, err := exec.exec(ctx, delGrantsSQL, tenantID, targetScopeKind, roleID); err != nil {
			return err
		}
		delSQL := fmt.Sprintf(
			"DELETE FROM %s WHERE tenant_id = %s AND target_scope_kind = %s AND role_id = %s",
			s.roleTemplatesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		affected, err := exec.exec(ctx, delSQL, tenantID, targetScopeKind, roleID)
		if err != nil {
			return err
		}
		if affected == 0 {
			return policy.ErrNotFound
		}
		return nil
	})
}

// GetRoleTemplate retrieves one role template by exact composite key.
func (s *Store) GetRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) (policy.RoleTemplate, error) {
	if err := policy.CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return policy.RoleTemplate{}, err
	}
	if s == nil || s.DB == nil || policy.ValidateTemplateTenant(tenantID) != nil || policy.ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(roleID) == "" {
		return policy.RoleTemplate{}, policy.ErrInvalid
	}
	roleID = strings.TrimSpace(roleID)
	return scopedRead(ctx, s, func(exec queryExec) (policy.RoleTemplate, error) {
		return s.getRoleTemplateWith(ctx, exec, tenantID, targetScopeKind, roleID)
	})
}

func (s *Store) getRoleTemplateWith(ctx context.Context, exec queryExec, tenantID, targetScopeKind, roleID string) (policy.RoleTemplate, error) {
	d := s.Dialect.Effective()
	query := fmt.Sprintf(
		"SELECT tenant_id, target_scope_kind, role_id, name, name_norm, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND target_scope_kind = %s AND role_id = %s",
		s.roleTemplatesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var (
		tpl        policy.RoleTemplate
		rawStatic  any
		createdRaw any
		updatedRaw any
	)
	if err := exec.queryRow(ctx, query, tenantID, targetScopeKind, roleID).Scan(
		&tpl.TenantID, &tpl.TargetScopeKind, &tpl.ID, &tpl.Name, &tpl.NameNorm,
		&tpl.Description, &rawStatic, &tpl.Version, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return policy.RoleTemplate{}, policy.ErrNotFound
		}
		return policy.RoleTemplate{}, err
	}
	isStatic, err := dbport.ParseBool(rawStatic)
	if err != nil {
		return policy.RoleTemplate{}, err
	}
	tpl.IsStatic = isStatic
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return policy.RoleTemplate{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return policy.RoleTemplate{}, err
	}
	tpl.CreatedAt = createdAt
	tpl.UpdatedAt = updatedAt
	return tpl, nil
}

// ListRoleTemplates lists role templates for (tenantID, targetScopeKind).
func (s *Store) ListRoleTemplates(ctx context.Context, tenantID, targetScopeKind string) ([]policy.RoleTemplate, error) {
	if err := policy.CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if s == nil || s.DB == nil || policy.ValidateTemplateTenant(tenantID) != nil || policy.ValidateScopeKind(targetScopeKind) != nil {
		return nil, policy.ErrInvalid
	}
	return scopedRead(ctx, s, func(exec queryExec) ([]policy.RoleTemplate, error) {
		d := s.Dialect.Effective()
		query := fmt.Sprintf(
			"SELECT tenant_id, target_scope_kind, role_id, name, name_norm, description, is_static, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND target_scope_kind = %s ORDER BY name ASC, role_id ASC",
			s.roleTemplatesTable(), d.Placeholder(1), d.Placeholder(2),
		)
		rows, err := exec.query(ctx, query, tenantID, targetScopeKind)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []policy.RoleTemplate
		for rows.Next() {
			var (
				tpl        policy.RoleTemplate
				rawStatic  any
				createdRaw any
				updatedRaw any
			)
			if err := rows.Scan(
				&tpl.TenantID, &tpl.TargetScopeKind, &tpl.ID, &tpl.Name, &tpl.NameNorm,
				&tpl.Description, &rawStatic, &tpl.Version, &createdRaw, &updatedRaw,
			); err != nil {
				return nil, err
			}
			isStatic, err := dbport.ParseBool(rawStatic)
			if err != nil {
				return nil, err
			}
			tpl.IsStatic = isStatic
			createdAt, err := dbport.ParseTimestamp(createdRaw)
			if err != nil {
				return nil, err
			}
			updatedAt, err := dbport.ParseTimestamp(updatedRaw)
			if err != nil {
				return nil, err
			}
			tpl.CreatedAt = createdAt
			tpl.UpdatedAt = updatedAt
			out = append(out, tpl)
		}
		return out, rows.Err()
	})
}

// SetTemplateGrant inserts, updates, or deletes (when Decision == Abstain) a grant on a role template.
func (s *Store) SetTemplateGrant(ctx context.Context, g policy.RoleTemplateGrant) error {
	if err := policy.CheckTemplateAccess(ctx, g.TenantID, true); err != nil {
		return err
	}
	if s == nil || s.DB == nil {
		return policy.ErrInvalid
	}
	if err := policy.ValidateRoleTemplateGrant(g); err != nil {
		return err
	}
	g.RoleID = strings.TrimSpace(g.RoleID)
	g.Permission = strings.TrimSpace(g.Permission)
	d := s.Dialect.Effective()
	return s.writeScoped(ctx, func(exec queryExec) error {
		if _, err := s.getRoleTemplateWith(ctx, exec, g.TenantID, g.TargetScopeKind, g.RoleID); err != nil {
			return err
		}
		if g.Decision == policy.Abstain {
			delSQL := fmt.Sprintf(
				"DELETE FROM %s WHERE tenant_id = %s AND target_scope_kind = %s AND role_id = %s AND permission = %s",
				s.roleTemplateGrantsTable(),
				d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			)
			_, err := exec.exec(ctx, delSQL, g.TenantID, g.TargetScopeKind, g.RoleID, g.Permission)
			return err
		}
		ts := dbport.TimestampParam(d, s.now())
		var upsertSQL string
		if d.Engine == dbport.EngineMySQL {
			upsertSQL = fmt.Sprintf(
				"INSERT INTO %s(tenant_id, target_scope_kind, role_id, permission, decision, updated_at) VALUES(%s) ON DUPLICATE KEY UPDATE decision = VALUES(decision), updated_at = VALUES(updated_at)",
				s.roleTemplateGrantsTable(), d.Placeholders(1, 6),
			)
		} else {
			upsertSQL = fmt.Sprintf(
				"INSERT INTO %s(tenant_id, target_scope_kind, role_id, permission, decision, updated_at) VALUES(%s) ON CONFLICT (tenant_id, target_scope_kind, role_id, permission) DO UPDATE SET decision = EXCLUDED.decision, updated_at = EXCLUDED.updated_at",
				s.roleTemplateGrantsTable(), d.Placeholders(1, 6),
			)
		}
		_, err := exec.exec(ctx, upsertSQL, g.TenantID, g.TargetScopeKind, g.RoleID, g.Permission, g.Decision.String(), ts)
		return err
	})
}

// ListTemplateGrants lists grants for (tenantID, targetScopeKind) and optional roleID.
func (s *Store) ListTemplateGrants(ctx context.Context, tenantID, targetScopeKind, roleID string) ([]policy.RoleTemplateGrant, error) {
	if err := policy.CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if s == nil || s.DB == nil || policy.ValidateTemplateTenant(tenantID) != nil || policy.ValidateScopeKind(targetScopeKind) != nil {
		return nil, policy.ErrInvalid
	}
	roleID = strings.TrimSpace(roleID)
	return scopedRead(ctx, s, func(exec queryExec) ([]policy.RoleTemplateGrant, error) {
		d := s.Dialect.Effective()
		conds := []string{
			fmt.Sprintf("tenant_id = %s", d.Placeholder(1)),
			fmt.Sprintf("target_scope_kind = %s", d.Placeholder(2)),
		}
		args := []any{tenantID, targetScopeKind}
		if roleID != "" {
			conds = append(conds, fmt.Sprintf("role_id = %s", d.Placeholder(3)))
			args = append(args, roleID)
		}
		query := fmt.Sprintf(
			"SELECT tenant_id, target_scope_kind, role_id, permission, decision, updated_at FROM %s WHERE %s ORDER BY role_id ASC, permission ASC",
			s.roleTemplateGrantsTable(), strings.Join(conds, " AND "),
		)
		rows, err := exec.query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []policy.RoleTemplateGrant
		for rows.Next() {
			var (
				g          policy.RoleTemplateGrant
				dec        string
				updatedRaw any
			)
			if err := rows.Scan(&g.TenantID, &g.TargetScopeKind, &g.RoleID, &g.Permission, &dec, &updatedRaw); err != nil {
				return nil, err
			}
			parsed, err := policy.ParseDecision(dec)
			if err != nil {
				return nil, err
			}
			updatedAt, err := dbport.ParseTimestamp(updatedRaw)
			if err != nil {
				return nil, err
			}
			g.Decision = parsed
			g.UpdatedAt = updatedAt
			out = append(out, g)
		}
		return out, rows.Err()
	})
}

// SnapshotTemplateRules resolves role decisions for (tenantID, targetScopeKind,
// roleIDs, permission), merging tenant template overrides over system defaults
// (tenant_id = "") per roleID.
func (s *Store) SnapshotTemplateRules(ctx context.Context, tenantID, targetScopeKind string, roleIDs []string, permission string) (map[string]policy.Decision, error) {
	if err := policy.CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if s == nil || s.DB == nil || policy.ValidateTemplateTenant(tenantID) != nil || policy.ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(permission) == "" {
		return nil, policy.ErrInvalid
	}
	if len(roleIDs) == 0 {
		return nil, nil
	}
	return scopedRead(ctx, s, func(exec queryExec) (map[string]policy.Decision, error) {
		d := s.Dialect.Effective()
		var query string
		var args []any
		if tenantID == "" {
			query = fmt.Sprintf(
				"SELECT tenant_id, role_id, decision FROM %s WHERE target_scope_kind = %s AND permission = %s AND tenant_id = ''",
				s.roleTemplateGrantsTable(), d.Placeholder(1), d.Placeholder(2),
			)
			args = []any{targetScopeKind, permission}
		} else {
			query = fmt.Sprintf(
				"SELECT tenant_id, role_id, decision FROM %s WHERE target_scope_kind = %s AND permission = %s AND (tenant_id = %s OR tenant_id = '')",
				s.roleTemplateGrantsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
			)
			args = []any{targetScopeKind, permission, tenantID}
		}
		rows, err := exec.query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		sysMap := make(map[string]policy.Decision)
		tenantMap := make(map[string]policy.Decision)
		for rows.Next() {
			var tid, rid, dec string
			if err := rows.Scan(&tid, &rid, &dec); err != nil {
				return nil, err
			}
			if !slices.Contains(roleIDs, rid) {
				continue
			}
			parsed, err := policy.ParseDecision(dec)
			if err != nil {
				return nil, err
			}
			if tid == "" {
				sysMap[rid] = parsed
			} else if tid == tenantID {
				tenantMap[rid] = parsed
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out := make(map[string]policy.Decision, len(roleIDs))
		for _, rid := range roleIDs {
			if d, ok := tenantMap[rid]; ok {
				out[rid] = d
			} else if d, ok := sysMap[rid]; ok {
				out[rid] = d
			}
		}
		return out, nil
	})
}

var _ policy.RoleTemplateStore = (*Store)(nil)
