package policy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// RoleTemplate defines a reusable role shared across every scope instance of
// TargetScopeKind (within TenantID, or system-wide default when TenantID == "").
type RoleTemplate struct {
	TenantID        string    `json:"tenant_id"`
	TargetScopeKind string    `json:"target_scope_kind"`
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	NameNorm        string    `json:"-"`
	Description     string    `json:"description,omitempty"`
	IsStatic        bool      `json:"is_static"`
	Version         int64     `json:"version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// RoleTemplateGrant binds one permission decision to a RoleTemplate.
type RoleTemplateGrant struct {
	TenantID        string    `json:"tenant_id"`
	TargetScopeKind string    `json:"target_scope_kind"`
	RoleID          string    `json:"role_id"`
	Permission      string    `json:"permission"`
	Decision        Decision  `json:"decision"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// RoleTemplateStore is an optional store interface for scope-kind role templates.
// Existing GrantStore implementations remain 100% source-compatible.
type RoleTemplateStore interface {
	CreateRoleTemplate(ctx context.Context, tpl RoleTemplate) (RoleTemplate, error)
	UpdateRoleTemplate(ctx context.Context, tpl RoleTemplate, expectedVersion int64) (RoleTemplate, error)
	DeleteRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) error
	GetRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) (RoleTemplate, error)
	ListRoleTemplates(ctx context.Context, tenantID, targetScopeKind string) ([]RoleTemplate, error)

	SetTemplateGrant(ctx context.Context, g RoleTemplateGrant) error
	ListTemplateGrants(ctx context.Context, tenantID, targetScopeKind, roleID string) ([]RoleTemplateGrant, error)

	// SnapshotTemplateRules resolves role decisions for (tenantID, targetScopeKind,
	// roleIDs, permission), merging tenant template overrides over system defaults
	// (tenant_id = "") per roleID.
	SnapshotTemplateRules(ctx context.Context, tenantID, targetScopeKind string, roleIDs []string, permission string) (map[string]Decision, error)
}

// CheckTemplateAccess enforces the trusted tenant on direct store calls.
// Bound callers can read system defaults but cannot modify them.
func CheckTemplateAccess(ctx context.Context, tenantID string, write bool) error {
	if ctx == nil {
		return ErrInvalid
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID && (tenantID != "" || write) {
		return scope.ErrDenied
	}
	return ctx.Err()
}

// ValidateTemplateTenant checks that tenantID is either "" (system default) or
// a trimmed non-wildcard identifier.
func ValidateTemplateTenant(tenantID string) error {
	if tenantID == "" {
		return nil
	}
	if strings.TrimSpace(tenantID) != tenantID || tenantID == "*" {
		return fmt.Errorf("%w: invalid template tenant_id %q", ErrInvalid, tenantID)
	}
	return nil
}

// ValidateScopeKind checks that targetScopeKind is a non-empty, trimmed,
// non-wildcard scope kind identifier.
func ValidateScopeKind(targetScopeKind string) error {
	if targetScopeKind == "" || strings.TrimSpace(targetScopeKind) != targetScopeKind || targetScopeKind == "*" {
		return fmt.Errorf("%w: invalid target_scope_kind %q", ErrInvalid, targetScopeKind)
	}
	return nil
}

// ValidateRoleTemplate checks structural invariants for RoleTemplate creation/update.
func ValidateRoleTemplate(tpl RoleTemplate) error {
	if err := ValidateTemplateTenant(tpl.TenantID); err != nil {
		return err
	}
	if err := ValidateScopeKind(tpl.TargetScopeKind); err != nil {
		return err
	}
	if strings.TrimSpace(tpl.ID) == "" || strings.TrimSpace(tpl.Name) == "" {
		return fmt.Errorf("%w: role template requires non-empty id and name", ErrInvalid)
	}
	return nil
}

// ValidateRoleTemplateGrant checks structural invariants for RoleTemplateGrant.
func ValidateRoleTemplateGrant(g RoleTemplateGrant) error {
	if err := ValidateTemplateTenant(g.TenantID); err != nil {
		return err
	}
	if err := ValidateScopeKind(g.TargetScopeKind); err != nil {
		return err
	}
	if strings.TrimSpace(g.RoleID) == "" || strings.TrimSpace(g.Permission) == "" {
		return fmt.Errorf("%w: template grant requires role_id and permission", ErrInvalid)
	}
	if g.Decision != Abstain && g.Decision != Allow && g.Decision != Deny {
		return fmt.Errorf("%w: invalid template grant decision", ErrInvalid)
	}
	return nil
}

type roleTemplateKey struct {
	tenantID        string
	targetScopeKind string
	roleID          string
}

type templateGrantKey struct {
	tenantID        string
	targetScopeKind string
	roleID          string
	permission      string
}

func (m *MemoryGrantStore) CreateRoleTemplate(ctx context.Context, tpl RoleTemplate) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return RoleTemplate{}, err
	}
	if err := ValidateRoleTemplate(tpl); err != nil {
		return RoleTemplate{}, err
	}
	tpl.ID = strings.TrimSpace(tpl.ID)
	tpl.Name = strings.TrimSpace(tpl.Name)
	tpl.NameNorm = strings.ToLower(tpl.Name)
	m.mu.Lock()
	defer m.mu.Unlock()
	k := roleTemplateKey{tenantID: tpl.TenantID, targetScopeKind: tpl.TargetScopeKind, roleID: tpl.ID}
	if _, exists := m.templates[k]; exists {
		return RoleTemplate{}, fmt.Errorf("%w: role template %q already exists", ErrConflict, tpl.ID)
	}
	for _, existing := range m.templates {
		if existing.TenantID == tpl.TenantID && existing.TargetScopeKind == tpl.TargetScopeKind && existing.NameNorm == tpl.NameNorm {
			return RoleTemplate{}, fmt.Errorf("%w: role template name %q already exists", ErrConflict, tpl.Name)
		}
	}
	now := m.now()
	tpl.Version = 1
	tpl.CreatedAt = now
	tpl.UpdatedAt = now
	m.templates[k] = tpl
	return tpl, nil
}

func (m *MemoryGrantStore) UpdateRoleTemplate(ctx context.Context, tpl RoleTemplate, expectedVersion int64) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return RoleTemplate{}, err
	}
	if expectedVersion <= 0 {
		return RoleTemplate{}, ErrInvalid
	}
	if err := ValidateRoleTemplate(tpl); err != nil {
		return RoleTemplate{}, err
	}
	tpl.ID = strings.TrimSpace(tpl.ID)
	tpl.Name = strings.TrimSpace(tpl.Name)
	tpl.NameNorm = strings.ToLower(tpl.Name)
	m.mu.Lock()
	defer m.mu.Unlock()
	k := roleTemplateKey{tenantID: tpl.TenantID, targetScopeKind: tpl.TargetScopeKind, roleID: tpl.ID}
	existing, ok := m.templates[k]
	if !ok {
		return RoleTemplate{}, ErrNotFound
	}
	if existing.IsStatic && existing.Name != tpl.Name {
		return RoleTemplate{}, ErrStaticRole
	}
	if existing.Version != expectedVersion {
		return RoleTemplate{}, fmt.Errorf("%w: expected version %d, actual %d", ErrConflict, expectedVersion, existing.Version)
	}
	for _, other := range m.templates {
		if other.TenantID == tpl.TenantID && other.TargetScopeKind == tpl.TargetScopeKind && other.ID != tpl.ID && other.NameNorm == tpl.NameNorm {
			return RoleTemplate{}, fmt.Errorf("%w: role template name %q already exists", ErrConflict, tpl.Name)
		}
	}
	existing.Name = tpl.Name
	existing.NameNorm = tpl.NameNorm
	existing.Description = tpl.Description
	existing.Version++
	existing.UpdatedAt = m.now()
	m.templates[k] = existing
	return existing, nil
}

func (m *MemoryGrantStore) DeleteRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) error {
	if err := CheckTemplateAccess(ctx, tenantID, true); err != nil {
		return err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(roleID) == "" {
		return ErrInvalid
	}
	roleID = strings.TrimSpace(roleID)
	m.mu.Lock()
	defer m.mu.Unlock()
	k := roleTemplateKey{tenantID: tenantID, targetScopeKind: targetScopeKind, roleID: roleID}
	existing, ok := m.templates[k]
	if !ok {
		return ErrNotFound
	}
	if existing.IsStatic {
		return ErrStaticRole
	}
	for gk := range m.templateGrants {
		if gk.tenantID == tenantID && gk.targetScopeKind == targetScopeKind && gk.roleID == roleID {
			delete(m.templateGrants, gk)
		}
	}
	delete(m.templates, k)
	return nil
}

func (m *MemoryGrantStore) GetRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return RoleTemplate{}, err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(roleID) == "" {
		return RoleTemplate{}, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	tpl, ok := m.templates[roleTemplateKey{tenantID: tenantID, targetScopeKind: targetScopeKind, roleID: strings.TrimSpace(roleID)}]
	if !ok {
		return RoleTemplate{}, ErrNotFound
	}
	return tpl, nil
}

func (m *MemoryGrantStore) ListRoleTemplates(ctx context.Context, tenantID, targetScopeKind string) ([]RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil {
		return nil, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []RoleTemplate
	for _, tpl := range m.templates {
		if tpl.TenantID == tenantID && tpl.TargetScopeKind == targetScopeKind {
			out = append(out, tpl)
		}
	}
	slices.SortFunc(out, func(a, b RoleTemplate) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryGrantStore) SetTemplateGrant(ctx context.Context, g RoleTemplateGrant) error {
	if err := CheckTemplateAccess(ctx, g.TenantID, true); err != nil {
		return err
	}
	if err := ValidateRoleTemplateGrant(g); err != nil {
		return err
	}
	g.RoleID = strings.TrimSpace(g.RoleID)
	g.Permission = strings.TrimSpace(g.Permission)
	m.mu.Lock()
	defer m.mu.Unlock()
	tk := roleTemplateKey{tenantID: g.TenantID, targetScopeKind: g.TargetScopeKind, roleID: g.RoleID}
	if _, exists := m.templates[tk]; !exists {
		return ErrNotFound
	}
	gk := templateGrantKey{tenantID: g.TenantID, targetScopeKind: g.TargetScopeKind, roleID: g.RoleID, permission: g.Permission}
	if g.Decision == Abstain {
		delete(m.templateGrants, gk)
		return nil
	}
	g.UpdatedAt = m.now()
	m.templateGrants[gk] = g
	return nil
}

func (m *MemoryGrantStore) ListTemplateGrants(ctx context.Context, tenantID, targetScopeKind, roleID string) ([]RoleTemplateGrant, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil {
		return nil, ErrInvalid
	}
	roleID = strings.TrimSpace(roleID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []RoleTemplateGrant
	for _, g := range m.templateGrants {
		if g.TenantID != tenantID || g.TargetScopeKind != targetScopeKind {
			continue
		}
		if roleID != "" && g.RoleID != roleID {
			continue
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b RoleTemplateGrant) int {
		if c := strings.Compare(a.RoleID, b.RoleID); c != 0 {
			return c
		}
		return strings.Compare(a.Permission, b.Permission)
	})
	return out, nil
}

func (m *MemoryGrantStore) SnapshotTemplateRules(ctx context.Context, tenantID, targetScopeKind string, roleIDs []string, permission string) (map[string]Decision, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil || strings.TrimSpace(permission) == "" {
		return nil, ErrInvalid
	}
	if len(roleIDs) == 0 {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]Decision, len(roleIDs))
	for _, rid := range roleIDs {
		if tenantID != "" {
			if g, ok := m.templateGrants[templateGrantKey{tenantID: tenantID, targetScopeKind: targetScopeKind, roleID: rid, permission: permission}]; ok {
				out[rid] = g.Decision
				continue
			}
		}
		if g, ok := m.templateGrants[templateGrantKey{tenantID: "", targetScopeKind: targetScopeKind, roleID: rid, permission: permission}]; ok {
			out[rid] = g.Decision
		}
	}
	return out, nil
}

var _ RoleTemplateStore = (*MemoryGrantStore)(nil)
