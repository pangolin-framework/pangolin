package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ProviderKind identifies which authority layer owns a permission grant.
type ProviderKind string

const (
	ProviderUser   ProviderKind = "user"
	ProviderRole   ProviderKind = "role"
	ProviderTenant ProviderKind = "tenant"
	ProviderSystem ProviderKind = "system"
)

// Valid reports whether k is a supported grant provider kind.
func (k ProviderKind) Valid() bool {
	switch k {
	case ProviderUser, ProviderRole, ProviderTenant, ProviderSystem:
		return true
	default:
		return false
	}
}

// DecisionString formats Decision for storage and JSON transport.
func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Deny:
		return "deny"
	default:
		return "abstain"
	}
}

// ParseDecision parses "allow", "deny", or "abstain".
func ParseDecision(s string) (Decision, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow":
		return Allow, nil
	case "deny":
		return Deny, nil
	case "abstain", "":
		return Abstain, nil
	default:
		return Abstain, fmt.Errorf("%w: unknown decision %q", ErrInvalid, s)
	}
}

// MarshalText encodes Decision as "allow", "deny", or "abstain".
func (d Decision) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalText decodes Decision from text.
func (d *Decision) UnmarshalText(text []byte) error {
	parsed, err := ParseDecision(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// PrincipalKey canonically formats a scope.PrincipalRef for ProviderUser grants.
func PrincipalKey(p scope.PrincipalRef) string {
	return p.Kind + ":" + p.ID
}

// Grant records one permission decision for a specific provider inside an exact
// owner scope (or empty ScopeRef for ProviderSystem).
type Grant struct {
	Scope       scope.ScopeRef `json:"scope"`
	Provider    ProviderKind   `json:"provider"`
	ProviderKey string         `json:"provider_key"`
	Permission  string         `json:"permission"`
	Decision    Decision       `json:"decision"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// ValidateGrant checks structural invariants for a Grant.
func ValidateGrant(g Grant) error {
	if !g.Provider.Valid() || strings.TrimSpace(g.ProviderKey) == "" || strings.TrimSpace(g.Permission) == "" {
		return fmt.Errorf("%w: grant requires valid provider, provider_key, and permission", ErrInvalid)
	}
	if g.Decision != Abstain && g.Decision != Allow && g.Decision != Deny {
		return fmt.Errorf("%w: invalid grant decision", ErrInvalid)
	}
	if g.Provider == ProviderSystem {
		if g.Scope != (scope.ScopeRef{}) {
			return fmt.Errorf("%w: system grants must use empty scope", ErrInvalid)
		}
		return nil
	}
	if err := scope.Validate(g.Scope); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// Role represents a custom or built-in static role owned by one exact ScopeRef.
type Role struct {
	Scope       scope.ScopeRef `json:"scope"`
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	IsStatic    bool           `json:"is_static"`
	Inheritable bool           `json:"inheritable,omitempty"`
	Version     int64          `json:"version"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// OriginManual identifies a role assignment created manually by an administrator
// (the default when RoleAssignment.Origin is left empty). External identity
// synchronizers (such as OIDC, SAML, or SCIM) supply distinct non-empty origins
// so effective roles are the union of active origins and one source can never
// revoke assignments owned by another source.
const (
	OriginManual    = "manual"
	MaxOriginLength = 128
)

// NormalizeOrigin trims origin, defaults empty strings to OriginManual, and
// validates that its length does not exceed MaxOriginLength.
func NormalizeOrigin(origin string) (string, error) {
	o := strings.TrimSpace(origin)
	if o == "" {
		return OriginManual, nil
	}
	if len(o) > MaxOriginLength {
		return "", fmt.Errorf("%w: origin exceeds %d bytes", ErrInvalid, MaxOriginLength)
	}
	return o, nil
}

// RoleAssignment links one principal to a role inside the same exact ScopeRef
// under an explicit ownership Origin (defaults to OriginManual).
type RoleAssignment struct {
	Scope      scope.ScopeRef     `json:"scope"`
	Principal  scope.PrincipalRef `json:"principal"`
	RoleID     string             `json:"role_id"`
	Origin     string             `json:"origin,omitempty"`
	AssignedAt time.Time          `json:"assigned_at"`
}

// GrantStore persists custom roles, principal-role assignments, and multi-provider
// permission grants strictly isolated by exact ScopeRef owner.
type GrantStore interface {
	SetGrant(ctx context.Context, grant Grant) error
	ListGrants(ctx context.Context, target scope.ScopeRef, provider ProviderKind, providerKey string) ([]Grant, error)
	SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error)

	CreateRole(ctx context.Context, role Role) (Role, error)
	UpdateRole(ctx context.Context, role Role, expectedVersion int64) (Role, error)
	DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error
	DeleteRoleCascade(ctx context.Context, target scope.ScopeRef, roleID string) error
	GetRole(ctx context.Context, target scope.ScopeRef, roleID string) (Role, error)
	GetRoleByName(ctx context.Context, target scope.ScopeRef, name string) (Role, error)
	ListRoles(ctx context.Context, target scope.ScopeRef) ([]Role, error)

	AssignRole(ctx context.Context, assignment RoleAssignment) error
	UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error
	UnassignRoleByOrigin(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID, origin string) error
	SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desiredRoleIDs []string) error
	PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error)
	RoleHolderCounts(ctx context.Context, target scope.ScopeRef) (map[string]int, error)
	RoleHolders(ctx context.Context, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error)
	ListRoleAssignments(ctx context.Context, target scope.ScopeRef) ([]RoleAssignment, error)
}

// RoleCursor identifies the last role returned in (name ASC, role_id ASC) order.
type RoleCursor struct {
	Name string `json:"n"`
	ID   string `json:"i"`
}

// RolePageQuery specifies a bounded database-level page query for scope roles.
type RolePageQuery struct {
	Target scope.ScopeRef
	Limit  int
	Offset int
	After  *RoleCursor
}

// RoleAssignmentCursor identifies the last role assignment returned in
// (role_id ASC, principal_kind ASC, principal_id ASC, origin ASC) order.
type RoleAssignmentCursor struct {
	RoleID        string `json:"r"`
	PrincipalKind string `json:"k"`
	PrincipalID   string `json:"p"`
	Origin        string `json:"o"`
}

// RoleAssignmentPageQuery specifies a bounded database-level page query for role assignments.
type RoleAssignmentPageQuery struct {
	Target scope.ScopeRef
	Limit  int
	Offset int
	After  *RoleAssignmentCursor
}

// PagedGrantStore is optionally implemented by GrantStore backends that paginate
// roles and role assignments directly in the database.
type PagedGrantStore interface {
	ListRolesPage(ctx context.Context, q RolePageQuery) ([]Role, int64, error)
	ListRoleAssignmentsPage(ctx context.Context, q RoleAssignmentPageQuery) ([]RoleAssignment, int64, error)
}

type grantKey struct {
	scope       scope.ScopeRef
	provider    ProviderKind
	providerKey string
	permission  string
}

type roleKey struct {
	scope  scope.ScopeRef
	roleID string
}

type assignKey struct {
	scope     scope.ScopeRef
	principal scope.PrincipalRef
	roleID    string
	origin    string
}

// MemoryGrantStore is an in-memory, concurrency-safe GrantStore suitable for
// tests and embedded single-process usage.
type MemoryGrantStore struct {
	mu             sync.RWMutex
	grants         map[grantKey]Grant
	roles          map[roleKey]Role
	assignments    map[assignKey]RoleAssignment
	templates      map[roleTemplateKey]RoleTemplate
	templateGrants map[templateGrantKey]RoleTemplateGrant
	clock          clock.Clock
}

// MemoryGrantStoreOption customizes MemoryGrantStore.
type MemoryGrantStoreOption func(*MemoryGrantStore)

// WithGrantStoreClock injects a deterministic Clock into MemoryGrantStore.
func WithGrantStoreClock(c clock.Clock) MemoryGrantStoreOption {
	return func(m *MemoryGrantStore) {
		if c != nil {
			m.clock = c
		}
	}
}

// NewMemoryGrantStore creates an empty in-memory GrantStore.
func NewMemoryGrantStore(opts ...MemoryGrantStoreOption) *MemoryGrantStore {
	m := &MemoryGrantStore{
		grants:         map[grantKey]Grant{},
		roles:          map[roleKey]Role{},
		assignments:    map[assignKey]RoleAssignment{},
		templates:      map[roleTemplateKey]RoleTemplate{},
		templateGrants: map[templateGrantKey]RoleTemplateGrant{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.clock = clock.Effective(m.clock)
	return m
}

func (m *MemoryGrantStore) now() time.Time {
	return clock.Effective(m.clock).Now().UTC()
}

func (m *MemoryGrantStore) SetGrant(ctx context.Context, g Grant) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateGrant(g); err != nil {
		return err
	}
	k := grantKey{
		scope:       g.Scope,
		provider:    g.Provider,
		providerKey: g.ProviderKey,
		permission:  g.Permission,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if g.Decision == Abstain {
		delete(m.grants, k)
		return nil
	}
	g.UpdatedAt = m.now()
	m.grants[k] = g
	return nil
}

func (m *MemoryGrantStore) ListGrants(ctx context.Context, target scope.ScopeRef, provider ProviderKind, providerKey string) ([]Grant, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider != "" && !provider.Valid() {
		return nil, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Grant
	for _, g := range m.grants {
		if g.Scope != target {
			continue
		}
		if provider != "" && g.Provider != provider {
			continue
		}
		if providerKey != "" && g.ProviderKey != providerKey {
			continue
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Grant) int {
		if c := strings.Compare(string(a.Provider), string(b.Provider)); c != 0 {
			return c
		}
		if c := strings.Compare(a.ProviderKey, b.ProviderKey); c != 0 {
			return c
		}
		return strings.Compare(a.Permission, b.Permission)
	})
	return out, nil
}

// ListGrantsForPermission returns target-scope and system grants matching
// permission in a single lock acquisition, implementing PermissionGrantLister.
func (m *MemoryGrantStore) ListGrantsForPermission(ctx context.Context, target scope.ScopeRef, permission string) ([]Grant, error) {
	if ctx == nil || scope.Validate(target) != nil || permission == "" {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Grant
	sysScope := scope.ScopeRef{}
	for _, g := range m.grants {
		if g.Permission != permission {
			continue
		}
		if g.Scope == target || (g.Scope == sysScope && g.Provider == ProviderSystem && g.ProviderKey == "system") {
			out = append(out, g)
		}
	}
	return out, nil
}

func mergeUserDecision(current, next Decision) Decision {
	if current == Deny || next == Deny {
		return Deny
	}
	if current == Allow || next == Allow {
		return Allow
	}
	return Abstain
}

func (m *MemoryGrantStore) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error) {
	if ctx == nil || permission == "" || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return Rules{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Rules{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var rules Rules
	if g, ok := m.grants[grantKey{scope: target, provider: ProviderUser, providerKey: PrincipalKey(principal), permission: permission}]; ok {
		rules.User = mergeUserDecision(rules.User, g.Decision)
	}
	if principal.Kind == "user" {
		if g, ok := m.grants[grantKey{scope: target, provider: ProviderUser, providerKey: principal.ID, permission: permission}]; ok {
			rules.User = mergeUserDecision(rules.User, g.Decision)
		}
	}
	if len(roleIDs) > 0 {
		rules.Roles = make([]Decision, 0, len(roleIDs))
		for _, rid := range roleIDs {
			if g, ok := m.grants[grantKey{scope: target, provider: ProviderRole, providerKey: rid, permission: permission}]; ok {
				rules.Roles = append(rules.Roles, g.Decision)
			}
		}
	}
	if g, ok := m.grants[grantKey{scope: target, provider: ProviderTenant, providerKey: target.TenantID, permission: permission}]; ok {
		rules.Tenant = g.Decision
	}
	if g, ok := m.grants[grantKey{scope: scope.ScopeRef{}, provider: ProviderSystem, providerKey: "system", permission: permission}]; ok {
		rules.System = g.Decision
	}
	return rules, nil
}

func (m *MemoryGrantStore) CreateRole(ctx context.Context, r Role) (Role, error) {
	if ctx == nil || scope.Validate(r.Scope) != nil || strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Name) == "" {
		return Role{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Role{}, err
	}
	r.ID = strings.TrimSpace(r.ID)
	r.Name = strings.TrimSpace(r.Name)
	m.mu.Lock()
	defer m.mu.Unlock()
	rk := roleKey{scope: r.Scope, roleID: r.ID}
	if _, exists := m.roles[rk]; exists {
		return Role{}, fmt.Errorf("%w: role id %q already exists", ErrConflict, r.ID)
	}
	for _, existing := range m.roles {
		if existing.Scope == r.Scope && strings.EqualFold(existing.Name, r.Name) {
			return Role{}, fmt.Errorf("%w: role name %q already exists in scope", ErrConflict, r.Name)
		}
	}
	now := m.now()
	r.Version = 1
	r.CreatedAt = now
	r.UpdatedAt = now
	m.roles[rk] = r
	return r, nil
}

func (m *MemoryGrantStore) UpdateRole(ctx context.Context, r Role, expectedVersion int64) (Role, error) {
	if ctx == nil || scope.Validate(r.Scope) != nil || strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Name) == "" || expectedVersion <= 0 {
		return Role{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Role{}, err
	}
	r.ID = strings.TrimSpace(r.ID)
	r.Name = strings.TrimSpace(r.Name)
	m.mu.Lock()
	defer m.mu.Unlock()
	rk := roleKey{scope: r.Scope, roleID: r.ID}
	existing, ok := m.roles[rk]
	if !ok {
		return Role{}, ErrNotFound
	}
	if existing.IsStatic && existing.Name != r.Name {
		return Role{}, ErrStaticRole
	}
	if existing.Version != expectedVersion {
		return Role{}, fmt.Errorf("%w: expected version %d, actual %d", ErrConflict, expectedVersion, existing.Version)
	}
	for _, other := range m.roles {
		if other.Scope == r.Scope && other.ID != r.ID && strings.EqualFold(other.Name, r.Name) {
			return Role{}, fmt.Errorf("%w: role name %q already exists in scope", ErrConflict, r.Name)
		}
	}
	existing.Name = r.Name
	existing.Description = r.Description
	existing.Version++
	existing.UpdatedAt = m.now()
	m.roles[rk] = existing
	return existing, nil
}

func (m *MemoryGrantStore) DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rk := roleKey{scope: target, roleID: roleID}
	existing, ok := m.roles[rk]
	if !ok {
		return ErrNotFound
	}
	if existing.IsStatic {
		return ErrStaticRole
	}
	for ak := range m.assignments {
		if ak.scope == target && ak.roleID == roleID {
			return ErrRoleInUse
		}
	}
	for gk := range m.grants {
		if gk.scope == target && gk.provider == ProviderRole && gk.providerKey == roleID {
			delete(m.grants, gk)
		}
	}
	delete(m.roles, rk)
	return nil
}

func (m *MemoryGrantStore) DeleteRoleCascade(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rk := roleKey{scope: target, roleID: roleID}
	existing, ok := m.roles[rk]
	if !ok {
		return ErrNotFound
	}
	if existing.IsStatic {
		return ErrStaticRole
	}
	for ak := range m.assignments {
		if ak.scope == target && ak.roleID == roleID {
			delete(m.assignments, ak)
		}
	}
	for gk := range m.grants {
		if gk.scope == target && gk.provider == ProviderRole && gk.providerKey == roleID {
			delete(m.grants, gk)
		}
	}
	delete(m.roles, rk)
	return nil
}

func (m *MemoryGrantStore) GetRole(ctx context.Context, target scope.ScopeRef, roleID string) (Role, error) {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return Role{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Role{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.roles[roleKey{scope: target, roleID: roleID}]
	if !ok {
		return Role{}, ErrNotFound
	}
	return r, nil
}

func (m *MemoryGrantStore) GetRoleByName(ctx context.Context, target scope.ScopeRef, name string) (Role, error) {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(name) == "" {
		return Role{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Role{}, err
	}
	want := strings.ToLower(strings.TrimSpace(name))
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.roles {
		if r.Scope == target && strings.ToLower(strings.TrimSpace(r.Name)) == want {
			return r, nil
		}
	}
	return Role{}, ErrNotFound
}

func (m *MemoryGrantStore) ListRoles(ctx context.Context, target scope.ScopeRef) ([]Role, error) {
	if ctx == nil || scope.Validate(target) != nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Role
	for _, r := range m.roles {
		if r.Scope == target {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Role) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryGrantStore) ListRolesPage(ctx context.Context, q RolePageQuery) ([]Role, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, ErrInvalid
	}
	all, err := m.ListRoles(ctx, q.Target)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []Role
	switch {
	case q.After != nil:
		for _, r := range all {
			if r.Name > q.After.Name || (r.Name == q.After.Name && r.ID > q.After.ID) {
				out = append(out, r)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]Role(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

func (m *MemoryGrantStore) AssignRole(ctx context.Context, a RoleAssignment) error {
	if ctx == nil || scope.Validate(a.Scope) != nil || strings.TrimSpace(a.RoleID) == "" || a.Principal.ID == "" || (a.Principal.Kind != "user" && a.Principal.Kind != "service") {
		return ErrInvalid
	}
	origin, err := NormalizeOrigin(a.Origin)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.roles[roleKey{scope: a.Scope, roleID: a.RoleID}]; !ok {
		return ErrNotFound
	}
	ak := assignKey{scope: a.Scope, principal: a.Principal, roleID: a.RoleID, origin: origin}
	if _, exists := m.assignments[ak]; exists {
		return nil
	}
	a.Origin = origin
	a.AssignedAt = m.now()
	m.assignments[ak] = a
	return nil
}

func (m *MemoryGrantStore) UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error {
	return m.UnassignRoleByOrigin(ctx, target, principal, roleID, OriginManual)
}

func (m *MemoryGrantStore) UnassignRoleByOrigin(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID, origin string) error {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" || principal.ID == "" {
		return ErrInvalid
	}
	normOrigin, err := NormalizeOrigin(origin)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.assignments, assignKey{scope: target, principal: principal, roleID: roleID, origin: normOrigin})
	return nil
}

func (m *MemoryGrantStore) SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desiredRoleIDs []string) error {
	if ctx == nil || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return ErrInvalid
	}
	normOrigin := strings.TrimSpace(origin)
	if normOrigin == "" || len(normOrigin) > MaxOriginLength {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	desired := make(map[string]struct{}, len(desiredRoleIDs))
	for _, rid := range desiredRoleIDs {
		rid = strings.TrimSpace(rid)
		if rid == "" {
			return ErrInvalid
		}
		desired[rid] = struct{}{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for rid := range desired {
		if _, ok := m.roles[roleKey{scope: target, roleID: rid}]; !ok {
			return ErrNotFound
		}
	}
	for ak := range m.assignments {
		if ak.scope == target && ak.principal == principal && ak.origin == normOrigin {
			if _, keep := desired[ak.roleID]; !keep {
				delete(m.assignments, ak)
			}
		}
	}
	now := m.now()
	for rid := range desired {
		ak := assignKey{scope: target, principal: principal, roleID: rid, origin: normOrigin}
		if _, exists := m.assignments[ak]; !exists {
			m.assignments[ak] = RoleAssignment{
				Scope:      target,
				Principal:  principal,
				RoleID:     rid,
				Origin:     normOrigin,
				AssignedAt: now,
			}
		}
	}
	return nil
}

func (m *MemoryGrantStore) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if ctx == nil || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]struct{}{}
	var out []string
	for ak := range m.assignments {
		if ak.scope == target && ak.principal == principal {
			if _, dup := seen[ak.roleID]; !dup {
				seen[ak.roleID] = struct{}{}
				out = append(out, ak.roleID)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (m *MemoryGrantStore) RoleHolderCounts(ctx context.Context, target scope.ScopeRef) (map[string]int, error) {
	if ctx == nil || scope.Validate(target) != nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	type holderKey struct {
		roleID    string
		principal scope.PrincipalRef
	}
	seen := map[holderKey]struct{}{}
	counts := map[string]int{}
	for ak := range m.assignments {
		if ak.scope == target {
			hk := holderKey{roleID: ak.roleID, principal: ak.principal}
			if _, dup := seen[hk]; !dup {
				seen[hk] = struct{}{}
				counts[ak.roleID]++
			}
		}
	}
	return counts, nil
}

func (m *MemoryGrantStore) RoleHolders(ctx context.Context, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error) {
	if ctx == nil || scope.Validate(target) != nil || strings.TrimSpace(roleID) == "" {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[scope.PrincipalRef]struct{}{}
	var out []scope.PrincipalRef
	for ak := range m.assignments {
		if ak.scope == target && ak.roleID == roleID {
			if _, dup := seen[ak.principal]; !dup {
				seen[ak.principal] = struct{}{}
				out = append(out, ak.principal)
			}
		}
	}
	slices.SortFunc(out, func(a, b scope.PrincipalRef) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryGrantStore) ListRoleAssignments(ctx context.Context, target scope.ScopeRef) ([]RoleAssignment, error) {
	if ctx == nil || scope.Validate(target) != nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []RoleAssignment
	for _, a := range m.assignments {
		if a.Scope == target {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b RoleAssignment) int {
		if c := strings.Compare(a.RoleID, b.RoleID); c != 0 {
			return c
		}
		if c := strings.Compare(a.Principal.Kind, b.Principal.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Principal.ID, b.Principal.ID); c != 0 {
			return c
		}
		return strings.Compare(a.Origin, b.Origin)
	})
	return out, nil
}

func (m *MemoryGrantStore) ListRoleAssignmentsPage(ctx context.Context, q RoleAssignmentPageQuery) ([]RoleAssignment, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, ErrInvalid
	}
	all, err := m.ListRoleAssignments(ctx, q.Target)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []RoleAssignment
	switch {
	case q.After != nil:
		for _, a := range all {
			if compareAssignmentAfter(a, *q.After) {
				out = append(out, a)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]RoleAssignment(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

func compareAssignmentAfter(a RoleAssignment, after RoleAssignmentCursor) bool {
	if a.RoleID != after.RoleID {
		return a.RoleID > after.RoleID
	}
	if a.Principal.Kind != after.PrincipalKind {
		return a.Principal.Kind > after.PrincipalKind
	}
	if a.Principal.ID != after.PrincipalID {
		return a.Principal.ID > after.PrincipalID
	}
	return a.Origin > after.Origin
}

var (
	_ GrantStore      = (*MemoryGrantStore)(nil)
	_ PagedGrantStore = (*MemoryGrantStore)(nil)
)

// GrantAuthorizer evaluates permissions against a GrantStore and optional
// PermissionDefinition Registry, honoring deny-by-default and explicit-deny
// precedence across user, role, tenant, and system providers as well as
// ancestor explicit-deny propagation and optional multi-hop/parallel DAG ancestry.
type GrantAuthorizer struct {
	Store            GrantStore
	Registry         *Registry
	Ancestry         scope.Ancestry
	InheritableRoles map[string]bool

	// Optional dynamic authorization extensions (zero values preserve legacy behavior).
	TemplateStore  RoleTemplateStore
	RoleResolvers  []RoleResolver
	RuleEvaluators []RuleEvaluator
}

func validPolicyPrincipal(p scope.PrincipalRef) bool {
	return p.ID != "" && strings.TrimSpace(p.ID) == p.ID && (p.Kind == "user" || p.Kind == "service")
}

func (a *GrantAuthorizer) effectiveTemplateStore() RoleTemplateStore {
	if a.TemplateStore != nil {
		return a.TemplateStore
	}
	if ts, ok := a.Store.(RoleTemplateStore); ok {
		if capCheck, hasCap := a.Store.(interface{ SupportsRoleTemplates() bool }); hasCap && !capCheck.SupportsRoleTemplates() {
			return nil
		}
		return ts
	}
	return nil
}

func (a *GrantAuthorizer) resolveAllRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	baseRoles, err := a.Store.PrincipalRoleIDs(ctx, target, principal)
	if err != nil {
		return nil, err
	}
	if len(a.RoleResolvers) == 0 {
		return baseRoles, nil
	}
	seen := make(map[string]struct{}, len(baseRoles))
	out := make([]string, 0, len(baseRoles))
	for _, rid := range baseRoles {
		if rid == "" {
			continue
		}
		if _, dup := seen[rid]; !dup {
			seen[rid] = struct{}{}
			out = append(out, rid)
		}
	}
	for _, r := range a.RoleResolvers {
		if !appliesToKind(r, target.Kind) {
			continue
		}
		dyn, rerr := r.ResolveRoles(ctx, target, principal)
		if rerr != nil {
			return nil, rerr
		}
		for _, rid := range dyn {
			rid = strings.TrimSpace(rid)
			if rid == "" {
				continue
			}
			if _, dup := seen[rid]; !dup {
				seen[rid] = struct{}{}
				out = append(out, rid)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

type dynamicBatchMap []map[string]Decision

func (a *GrantAuthorizer) prepareDynamicBatch(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, defs []PermissionDefinition, scopeKind string) (dynamicBatchMap, error) {
	if len(a.RuleEvaluators) == 0 {
		return nil, nil
	}
	hasBatch := false
	for _, ev := range a.RuleEvaluators {
		if _, ok := ev.(BatchRuleEvaluator); ok {
			hasBatch = true
			break
		}
	}
	if !hasBatch {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(defs))
	codes := make([]string, 0, len(defs))
	addCode := func(code string) {
		if code == "" {
			return
		}
		if _, dup := seen[code]; !dup {
			seen[code] = struct{}{}
			codes = append(codes, code)
		}
	}
	for _, d := range defs {
		if !d.AllowsScopeKind(scopeKind) {
			continue
		}
		addCode(d.Code)
		if a.Registry != nil {
			for _, anc := range a.Registry.Ancestors(d.Code) {
				addCode(anc)
			}
		}
	}
	if len(codes) == 0 {
		return nil, nil
	}
	slices.Sort(codes)
	out := make(dynamicBatchMap, len(a.RuleEvaluators))
	for i, ev := range a.RuleEvaluators {
		bev, ok := ev.(BatchRuleEvaluator)
		if !ok || !appliesToKind(bev, target.Kind) {
			continue
		}
		res, err := bev.EvaluateBatch(ctx, target, principal, codes)
		if err != nil {
			return nil, err
		}
		out[i] = res
	}
	return out, nil
}

func (a *GrantAuthorizer) evalDynamicRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string, batch dynamicBatchMap) (Decision, error) {
	if len(a.RuleEvaluators) == 0 {
		return Abstain, nil
	}
	denied := false
	allowed := false
	for i, ev := range a.RuleEvaluators {
		if !appliesToKind(ev, target.Kind) {
			continue
		}
		var (
			d   Decision
			err error
		)
		if i < len(batch) && batch[i] != nil {
			d = batch[i][permission]
		} else {
			d, err = ev.Evaluate(ctx, target, principal, permission)
			if err != nil {
				return Abstain, err
			}
		}
		switch d {
		case Deny:
			denied = true
		case Allow:
			allowed = true
		case Abstain:
		default:
			return Abstain, fmt.Errorf("%w: invalid dynamic rule decision %d", ErrInvalid, d)
		}
	}
	if denied {
		return Deny, nil
	}
	if allowed {
		return Allow, nil
	}
	return Abstain, nil
}

func (a *GrantAuthorizer) snapshotCombinedRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error) {
	tplStore := a.effectiveTemplateStore()
	if tplStore == nil || len(roleIDs) == 0 {
		return a.Store.SnapshotRules(ctx, target, principal, roleIDs, permission)
	}
	var (
		rules       Rules
		instRoleDec = make(map[string]Decision, len(roleIDs))
	)
	if lister, ok := a.Store.(PermissionGrantLister); ok {
		grants, err := lister.ListGrantsForPermission(ctx, target, permission)
		if err != nil {
			return Rules{}, err
		}
		canonicalPrincipal := PrincipalKey(principal)
		roleSet := make(map[string]bool, len(roleIDs))
		for _, rid := range roleIDs {
			roleSet[rid] = true
		}
		for _, g := range grants {
			if g.Permission != permission {
				continue
			}
			switch g.Provider {
			case ProviderUser:
				if g.Scope == target && (g.ProviderKey == canonicalPrincipal || (principal.Kind == "user" && g.ProviderKey == principal.ID)) {
					rules.User = mergeUserDecision(rules.User, g.Decision)
				}
			case ProviderRole:
				if g.Scope == target && roleSet[g.ProviderKey] && g.Decision != Abstain {
					instRoleDec[g.ProviderKey] = g.Decision
				}
			case ProviderTenant:
				if g.Scope == target && g.ProviderKey == target.TenantID {
					rules.Tenant = g.Decision
				}
			case ProviderSystem:
				if g.Scope == (scope.ScopeRef{}) && g.ProviderKey == "system" {
					rules.System = g.Decision
				}
			}
		}
	} else {
		baseRules, err := a.Store.SnapshotRules(ctx, target, principal, nil, permission)
		if err != nil {
			return Rules{}, err
		}
		rules = baseRules
		roleGrants, err := a.Store.ListGrants(ctx, target, ProviderRole, "")
		if err != nil {
			return Rules{}, err
		}
		roleSet := make(map[string]bool, len(roleIDs))
		for _, rid := range roleIDs {
			roleSet[rid] = true
		}
		for _, g := range roleGrants {
			if g.Permission == permission && roleSet[g.ProviderKey] && g.Decision != Abstain {
				instRoleDec[g.ProviderKey] = g.Decision
			}
		}
	}
	missing := make([]string, 0, len(roleIDs))
	for _, rid := range roleIDs {
		if _, hasInst := instRoleDec[rid]; !hasInst {
			missing = append(missing, rid)
		}
	}
	var tplDec map[string]Decision
	if len(missing) > 0 {
		var err error
		tplDec, err = tplStore.SnapshotTemplateRules(ctx, target.TenantID, target.Kind, missing, permission)
		if err != nil {
			return Rules{}, err
		}
	}
	rules.Roles = make([]Decision, 0, len(roleIDs))
	for _, rid := range roleIDs {
		if d, hasInst := instRoleDec[rid]; hasInst {
			if d != Abstain {
				rules.Roles = append(rules.Roles, d)
			}
			continue
		}
		if d, hasTpl := tplDec[rid]; hasTpl && d != Abstain {
			rules.Roles = append(rules.Roles, d)
		}
	}
	return rules, nil
}

// Authorize implements Authorizer for the current trusted scope binding.
func (a *GrantAuthorizer) Authorize(ctx context.Context, permission string) error {
	if a == nil || a.Store == nil || ctx == nil || permission == "" {
		return scope.ErrDenied
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if e := identity.CheckDelegation(ctx, permission); e != nil {
		return e
	}
	return a.AuthorizePrincipal(ctx, b.Ref, b.Principal, permission)
}

func (a *GrantAuthorizer) prepareEvaluation(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) ([]string, error) {
	if a == nil || a.Store == nil || ctx == nil || permission == "" || strings.TrimSpace(permission) != permission || scope.Validate(target) != nil || !validPolicyPrincipal(principal) {
		return nil, scope.ErrDenied
	}
	if a.Registry != nil {
		if err := a.Registry.ValidateForScope(permission, target.Kind); err != nil {
			return nil, fmt.Errorf("%w: %w", scope.ErrDenied, err)
		}
	}
	return a.resolveAllRoles(ctx, target, principal)
}

func (a *GrantAuthorizer) filterInheritableRoles(ctx context.Context, target scope.ScopeRef, roleIDs []string) ([]string, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	var out []string
	for _, rid := range roleIDs {
		if a.InheritableRoles[rid] {
			out = append(out, rid)
			continue
		}
		role, err := a.Store.GetRole(ctx, target, rid)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		if role.Inheritable || a.InheritableRoles[role.Name] {
			out = append(out, rid)
		}
	}
	return out, nil
}

func hasLayerExplicitDeny(rules Rules, providers ...ProviderKind) bool {
	for _, p := range providers {
		switch p {
		case ProviderSystem:
			if rules.System == Deny {
				return true
			}
		case ProviderTenant:
			if rules.Tenant == Deny {
				return true
			}
		}
	}
	return false
}

// Providers without a kind declaration remain applicable to every scope.
func appliesToKind(provider any, kind string) bool {
	if provider == nil {
		return false
	}
	scoped, ok := provider.(interface{ Kinds() []string })
	return !ok || slices.Contains(scoped.Kinds(), kind)
}

func (a *GrantAuthorizer) dynamicFor(kind string) bool {
	for _, r := range a.RoleResolvers {
		if appliesToKind(r, kind) {
			return true
		}
	}
	for _, ev := range a.RuleEvaluators {
		if appliesToKind(ev, kind) {
			return true
		}
	}
	return false
}

// Dynamic authorization treats explicit system and tenant denials as hard
// restrictions, including on permission ancestors. Keep static precedence intact.
func (a *GrantAuthorizer) allowed(target scope.ScopeRef, rules Rules) bool {
	if hasLayerExplicitDeny(rules, ProviderSystem, ProviderTenant) && a.dynamicFor(target.Kind) {
		return false
	}
	return Allowed(rules)
}

func (a *GrantAuthorizer) snapshotWithPermissionAncestors(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (permRules Rules, ancDenied bool, anyAncDenied bool, err error) {
	if a.Registry != nil {
		for _, anc := range a.Registry.Ancestors(permission) {
			ar, e := a.snapshotCombinedRules(ctx, target, principal, roleIDs, anc)
			if e != nil {
				return Rules{}, false, false, e
			}
			if RulesExplicitlyDenied(ar) {
				anyAncDenied = true
				if !a.allowed(target, ar) {
					ancDenied = true
				}
			}
		}
	}
	permRules, err = a.snapshotCombinedRules(ctx, target, principal, roleIDs, permission)
	return permRules, ancDenied, anyAncDenied, err
}

func (a *GrantAuthorizer) scopeBindingFor(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) scope.ScopeBinding {
	if b, ok := scope.Current(ctx); ok && b.Ref == target && b.Principal == principal {
		return b
	}
	return scope.ScopeBinding{Ref: target, Principal: principal}
}

func (a *GrantAuthorizer) evaluateWithAncestry(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string, targetRoleIDs []string, batch dynamicBatchMap) (bool, error) {
	binding := a.scopeBindingFor(ctx, target, principal)
	ancestors, err := a.Ancestry.Ancestors(ctx, binding)
	if err != nil {
		return false, err
	}
	conflictMode := a.Ancestry.ParallelConflict(target.Kind)

	targetRules, targetAncDenied, _, err := a.snapshotWithPermissionAncestors(ctx, target, principal, targetRoleIDs, permission)
	if err != nil {
		return false, err
	}
	// Hard boundaries (always evaluated before positive grants in every mode):
	// 1. Target scope explicit deny (un-overridden) on permission or permission ancestors.
	if targetAncDenied || (RulesExplicitlyDenied(targetRules) && !a.allowed(target, targetRules)) {
		return false, nil
	}
	// 2. System/Tenant layer explicit deny at target.
	if hasLayerExplicitDeny(targetRules, ProviderSystem, ProviderTenant) {
		return false, nil
	}
	// 3. Dynamic rule explicit deny on permission ancestors or target permission.
	if a.Registry != nil && len(a.RuleEvaluators) > 0 {
		for _, anc := range a.Registry.Ancestors(permission) {
			da, derr := a.evalDynamicRules(ctx, target, principal, anc, batch)
			if derr != nil {
				return false, derr
			}
			if da == Deny {
				return false, nil
			}
		}
	}
	dynDec, err := a.evalDynamicRules(ctx, target, principal, permission, batch)
	if err != nil {
		return false, err
	}
	if dynDec == Deny {
		return false, nil
	}

	type ancEval struct {
		node       scope.AncestorNode
		allRoles   []string
		inhRoles   []string
		allRules   Rules
		allAncDeny bool
		posRules   Rules
		posAncDeny bool
		posLoaded  bool
	}
	evals := make([]ancEval, len(ancestors))
	for i, anc := range ancestors {
		allRoles, err := a.Store.PrincipalRoleIDs(ctx, anc.Ref, principal)
		if err != nil {
			return false, err
		}
		allRules, allAncDeny, _, err := a.snapshotWithPermissionAncestors(ctx, anc.Ref, principal, allRoles, permission)
		if err != nil {
			return false, err
		}
		ev := ancEval{
			node:       anc,
			allRoles:   allRoles,
			allRules:   allRules,
			allAncDeny: allAncDeny,
		}
		// Hard boundaries: HardRestriction ancestor deny, or ProviderSystem/ProviderTenant deny.
		if anc.HardRestriction && (allAncDeny || (RulesExplicitlyDenied(allRules) && !a.allowed(anc.Ref, allRules))) {
			return false, nil
		}
		if hasLayerExplicitDeny(allRules, ProviderSystem, ProviderTenant) {
			return false, nil
		}
		if anc.Ref.Kind == "tenant" && (allAncDeny || (RulesExplicitlyDenied(allRules) && !a.allowed(anc.Ref, allRules))) {
			return false, nil
		}
		evals[i] = ev
	}

	loadPositive := func(ev *ancEval) error {
		if ev.posLoaded || !ev.node.PositiveReachable {
			return nil
		}
		inhRoles, err := a.filterInheritableRoles(ctx, ev.node.Ref, ev.allRoles)
		if err != nil {
			return err
		}
		posRules, posAncDeny, _, err := a.snapshotWithPermissionAncestors(ctx, ev.node.Ref, principal, inhRoles, permission)
		if err != nil {
			return err
		}
		ev.inhRoles = inhRoles
		ev.posRules = posRules
		ev.posAncDeny = posAncDeny
		ev.posLoaded = true
		return nil
	}

	if conflictMode == scope.ParallelPrecedenceOverride {
		if a.allowed(target, targetRules) {
			return true, nil
		}
		for i := range evals {
			ev := &evals[i]
			if ev.node.PositiveReachable {
				if err := loadPositive(ev); err != nil {
					return false, err
				}
			}
			deniedHere := ev.allAncDeny || (RulesExplicitlyDenied(ev.allRules) && !a.allowed(ev.node.Ref, ev.allRules))
			if ev.node.PositiveReachable && !deniedHere && !ev.posAncDeny && a.allowed(ev.node.Ref, ev.posRules) {
				return true, nil
			}
			if deniedHere {
				return false, nil
			}
		}
		return dynDec == Allow && targetRules.User == Abstain && !RulesExplicitlyDenied(targetRules), nil
	}

	// Default: ParallelDenyWins (fail-closed intersection).
	for i := range evals {
		ev := &evals[i]
		if ev.allAncDeny || (RulesExplicitlyDenied(ev.allRules) && !a.allowed(ev.node.Ref, ev.allRules)) {
			return false, nil
		}
	}
	if a.allowed(target, targetRules) {
		return true, nil
	}
	for i := range evals {
		ev := &evals[i]
		if !ev.node.PositiveReachable {
			continue
		}
		if err := loadPositive(ev); err != nil {
			return false, err
		}
		if !ev.posAncDeny && a.allowed(ev.node.Ref, ev.posRules) {
			return true, nil
		}
	}
	return dynDec == Allow && targetRules.User == Abstain && !RulesExplicitlyDenied(targetRules), nil
}

// AuthorizePrincipal implements PrincipalAuthorizer by evaluating positive
// permission grants and explicit/ancestor denies for an explicit (target,
// principal) pair without modifying context identity.
func (a *GrantAuthorizer) AuthorizePrincipal(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) error {
	roleIDs, err := a.prepareEvaluation(ctx, target, principal, permission)
	if err != nil {
		return err
	}
	if a.Ancestry != nil {
		ok, err := a.evaluateWithAncestry(ctx, target, principal, permission, roleIDs, nil)
		if err != nil {
			return err
		}
		if !ok {
			return scope.ErrDenied
		}
		return nil
	}
	if a.Registry != nil {
		for _, anc := range a.Registry.Ancestors(permission) {
			ancRules, err := a.snapshotCombinedRules(ctx, target, principal, roleIDs, anc)
			if err != nil {
				return err
			}
			if RulesExplicitlyDenied(ancRules) && !a.allowed(target, ancRules) {
				return scope.ErrDenied
			}
			dynAnc, err := a.evalDynamicRules(ctx, target, principal, anc, nil)
			if err != nil {
				return err
			}
			if dynAnc == Deny {
				return scope.ErrDenied
			}
		}
	}
	rules, err := a.snapshotCombinedRules(ctx, target, principal, roleIDs, permission)
	if err != nil {
		return err
	}
	dynDec, err := a.evalDynamicRules(ctx, target, principal, permission, nil)
	if err != nil {
		return err
	}
	if dynDec == Deny {
		return scope.ErrDenied
	}
	if a.allowed(target, rules) {
		return nil
	}
	if dynDec == Allow && !RulesExplicitlyDenied(rules) {
		return nil
	}
	return scope.ErrDenied
}

// CheckRestrictions implements RestrictionChecker by verifying scope-kind
// validity and ensuring no explicit deny exists on the permission or any
// ancestor across user, role, tenant, system, template, or dynamic rule layers
// (and scope ancestors when Ancestry is configured). It never grants positive access.
func (a *GrantAuthorizer) CheckRestrictions(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) error {
	roleIDs, err := a.prepareEvaluation(ctx, target, principal, permission)
	if err != nil {
		return err
	}
	if a.Ancestry != nil {
		ancestors, err := a.Ancestry.Ancestors(ctx, a.scopeBindingFor(ctx, target, principal))
		if err != nil {
			return err
		}
		for _, anc := range ancestors {
			ancRoles, err := a.Store.PrincipalRoleIDs(ctx, anc.Ref, principal)
			if err != nil {
				return err
			}
			ancRules, _, anyPermAncDeny, err := a.snapshotWithPermissionAncestors(ctx, anc.Ref, principal, ancRoles, permission)
			if err != nil {
				return err
			}
			if anyPermAncDeny || RulesExplicitlyDenied(ancRules) {
				return scope.ErrDenied
			}
		}
	}
	if a.Registry != nil {
		for _, anc := range a.Registry.Ancestors(permission) {
			ancRules, err := a.snapshotCombinedRules(ctx, target, principal, roleIDs, anc)
			if err != nil {
				return err
			}
			if RulesExplicitlyDenied(ancRules) {
				return scope.ErrDenied
			}
			dynAnc, err := a.evalDynamicRules(ctx, target, principal, anc, nil)
			if err != nil {
				return err
			}
			if dynAnc == Deny {
				return scope.ErrDenied
			}
		}
	}
	rules, err := a.snapshotCombinedRules(ctx, target, principal, roleIDs, permission)
	if err != nil {
		return err
	}
	if RulesExplicitlyDenied(rules) {
		return scope.ErrDenied
	}
	dynDec, err := a.evalDynamicRules(ctx, target, principal, permission, nil)
	if err != nil {
		return err
	}
	if dynDec == Deny {
		return scope.ErrDenied
	}
	return nil
}

// EffectivePermissions returns all declared permission codes currently allowed
// for the caller in the active ScopeBinding, sorted lexicographically.
func (a *GrantAuthorizer) EffectivePermissions(ctx context.Context) ([]string, error) {
	if a == nil || a.Store == nil || a.Registry == nil || ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok || !validPolicyPrincipal(b.Principal) {
		return nil, scope.ErrDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	roleIDs, err := a.resolveAllRoles(ctx, b.Ref, b.Principal)
	if err != nil {
		return nil, err
	}
	defs := a.Registry.All()
	batch, err := a.prepareDynamicBatch(ctx, b.Ref, b.Principal, defs, b.Ref.Kind)
	if err != nil {
		return nil, err
	}
	if a.Ancestry != nil {
		var effective []string
		for _, d := range defs {
			if !d.AllowsScopeKind(b.Ref.Kind) {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			allowed, err := a.evaluateWithAncestry(ctx, b.Ref, b.Principal, d.Code, roleIDs, batch)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
			if err := identity.CheckDelegation(ctx, d.Code); err != nil {
				if permissionDeniedOnly(err) {
					continue
				}
				return nil, err
			}
			effective = append(effective, d.Code)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return effective, nil
	}
	deniedAncestors := make(map[string]bool, len(defs))
	allowedSet := make(map[string]bool, len(defs))
	for _, d := range defs {
		if !d.AllowsScopeKind(b.Ref.Kind) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rules, err := a.snapshotCombinedRules(ctx, b.Ref, b.Principal, roleIDs, d.Code)
		if err != nil {
			return nil, err
		}
		dynDec, err := a.evalDynamicRules(ctx, b.Ref, b.Principal, d.Code, batch)
		if err != nil {
			return nil, err
		}
		if dynDec == Deny {
			deniedAncestors[d.Code] = true
			continue
		}
		isAllowed := a.allowed(b.Ref, rules)
		if RulesExplicitlyDenied(rules) && !isAllowed {
			deniedAncestors[d.Code] = true
		}
		if isAllowed || (dynDec == Allow && !RulesExplicitlyDenied(rules)) {
			allowedSet[d.Code] = true
		}
	}
	var effective []string
	for _, d := range defs {
		if !allowedSet[d.Code] {
			continue
		}
		blocked := false
		for _, anc := range a.Registry.Ancestors(d.Code) {
			if deniedAncestors[anc] {
				blocked = true
				break
			}
			if len(a.RuleEvaluators) > 0 {
				dynAnc, derr := a.evalDynamicRules(ctx, b.Ref, b.Principal, anc, batch)
				if derr != nil {
					return nil, derr
				}
				if dynAnc == Deny {
					blocked = true
					break
				}
			}
		}
		if !blocked {
			if err := identity.CheckDelegation(ctx, d.Code); err != nil {
				if permissionDeniedOnly(err) {
					continue
				}
				return nil, err
			}
			effective = append(effective, d.Code)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return effective, nil
}

var (
	_ Authorizer          = (*GrantAuthorizer)(nil)
	_ PrincipalAuthorizer = (*GrantAuthorizer)(nil)
	_ RestrictionChecker  = (*GrantAuthorizer)(nil)
)

// ManagerOption configures optional behavior on Manager.
type ManagerOption func(*Manager)

// WithPermissionCodes overrides the default read and manage permission codes
// checked by Manager methods (defaults: permissions.read and permissions.manage).
// Empty strings leave the corresponding default unchanged.
func WithPermissionCodes(readCode, manageCode string) ManagerOption {
	return func(m *Manager) {
		if strings.TrimSpace(readCode) != "" {
			m.readPerm = strings.TrimSpace(readCode)
		}
		if strings.TrimSpace(manageCode) != "" {
			m.managePerm = strings.TrimSpace(manageCode)
		}
	}
}

// WithRoleTemplateStore attaches a RoleTemplateStore for managing scope-kind
// role templates from the tenant control plane.
func WithRoleTemplateStore(ts RoleTemplateStore) ManagerOption {
	return func(m *Manager) {
		m.templateStore = ts
	}
}

// Manager is the authorized application port for managing custom roles,
// role assignments, and permission grants within the active scope.
type Manager struct {
	store         GrantStore
	templateStore RoleTemplateStore
	registry      *Registry
	authorizer    Authorizer
	readPerm      string
	managePerm    string
}

// NewManager constructs a permission management service. When authorizer is nil,
// a GrantAuthorizer backed by store and registry is used.
func NewManager(store GrantStore, registry *Registry, authorizer Authorizer, opts ...ManagerOption) (*Manager, error) {
	if store == nil || registry == nil {
		return nil, ErrInvalid
	}
	if authorizer == nil {
		authorizer = &GrantAuthorizer{Store: store, Registry: registry}
	}
	m := &Manager{
		store:      store,
		registry:   registry,
		authorizer: authorizer,
		readPerm:   PermissionPermissionsRead,
		managePerm: PermissionPermissionsManage,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.templateStore == nil {
		if ts, ok := store.(RoleTemplateStore); ok {
			if capCheck, hasCap := store.(interface{ SupportsRoleTemplates() bool }); !hasCap || capCheck.SupportsRoleTemplates() {
				m.templateStore = ts
			}
		}
	}
	return m, nil
}

// Registry returns the immutable permission definition registry.
func (m *Manager) Registry() *Registry { return m.registry }

// Authorizer returns the configured Authorizer.
func (m *Manager) Authorizer() Authorizer { return m.authorizer }

// ListDefinitions returns all groups and definitions visible to callers holding read permission.
func (m *Manager) ListDefinitions(ctx context.Context) ([]PermissionGroup, []PermissionDefinition, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, nil, err
	}
	return m.registry.Groups(), m.registry.All(), nil
}

// EffectivePermissions lists registered permissions allowed by the configured
// authorizer in the active scope. Operations must still enforce resource policies.
func (m *Manager) EffectivePermissions(ctx context.Context) ([]string, error) {
	// Only the unwrapped grant evaluator with the same definition set can
	// batch role reads. A decorator may inherit its list method by embedding.
	if ga, ok := m.authorizer.(*GrantAuthorizer); ok && ga != nil && ga.Registry == m.registry {
		return ga.EffectivePermissions(ctx)
	}
	if ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var allowed []string
	for _, code := range m.registry.codes {
		if !m.registry.defs[code].AllowsScopeKind(b.Ref.Kind) {
			continue
		}
		err := Require(ctx, m.authorizer, code, nil)
		if err != nil && !permissionDeniedOnly(err) {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err == nil {
			allowed = append(allowed, code)
		}
	}
	return allowed, nil
}

// A denial joined with an authority or storage failure is still a failure.
func permissionDeniedOnly(err error) bool {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		for _, cause := range causes {
			if !permissionDeniedOnly(cause) {
				return false
			}
		}
		return len(causes) > 0
	case interface{ Unwrap() error }:
		return permissionDeniedOnly(e.Unwrap())
	default:
		return errors.Is(err, scope.ErrDenied)
	}
}

// SetGrant validates the permission code against the Registry and persists the grant
// in the caller's active scope (or empty scope only if ProviderSystem is explicitly allowed).
func (m *Manager) SetGrant(ctx context.Context, provider ProviderKind, providerKey, permission string, decision Decision) error {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	if provider == ProviderSystem {
		return fmt.Errorf("%w: system grants require host-level administration", scope.ErrDenied)
	}
	if err := m.registry.ValidateForScope(permission, b.Ref.Kind); err != nil {
		return err
	}
	if provider == ProviderRole {
		if _, err := m.store.GetRole(ctx, b.Ref, providerKey); err != nil {
			return err
		}
	}
	if provider == ProviderTenant {
		providerKey = b.Ref.TenantID
	}
	return m.store.SetGrant(ctx, Grant{
		Scope:       b.Ref,
		Provider:    provider,
		ProviderKey: providerKey,
		Permission:  permission,
		Decision:    decision,
	})
}

// ListGrants lists grants inside the caller's active scope.
func (m *Manager) ListGrants(ctx context.Context, provider ProviderKind, providerKey string) ([]Grant, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return m.store.ListGrants(ctx, b.Ref, provider, providerKey)
}

// CreateRole creates a custom role inside the caller's active scope.
func (m *Manager) CreateRole(ctx context.Context, id, name, description string) (Role, error) {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return Role{}, err
	}
	b, _ := scope.Current(ctx)
	return m.store.CreateRole(ctx, Role{
		Scope:       b.Ref,
		ID:          id,
		Name:        name,
		Description: description,
		IsStatic:    false,
	})
}

// UpdateRole updates a custom role's name/description using optimistic locking.
func (m *Manager) UpdateRole(ctx context.Context, id, name, description string, expectedVersion int64) (Role, error) {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return Role{}, err
	}
	b, _ := scope.Current(ctx)
	return m.store.UpdateRole(ctx, Role{
		Scope:       b.Ref,
		ID:          id,
		Name:        name,
		Description: description,
	}, expectedVersion)
}

// DeleteRole deletes an unassigned, non-static role inside the caller's active scope.
func (m *Manager) DeleteRole(ctx context.Context, roleID string) error {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	return m.store.DeleteRole(ctx, b.Ref, roleID)
}

// DeleteRoleCascade removes all role assignments and role grants for a non-static
// role and deletes the role atomically inside the caller's active scope.
func (m *Manager) DeleteRoleCascade(ctx context.Context, roleID string) error {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	return m.store.DeleteRoleCascade(ctx, b.Ref, roleID)
}

// GetRoleByName looks up a role by case-insensitive name inside the caller's active scope.
func (m *Manager) GetRoleByName(ctx context.Context, name string) (Role, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return Role{}, err
	}
	b, _ := scope.Current(ctx)
	return m.store.GetRoleByName(ctx, b.Ref, name)
}

// ListRoles lists all roles inside the caller's active scope.
func (m *Manager) ListRoles(ctx context.Context) ([]Role, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return m.store.ListRoles(ctx, b.Ref)
}

// ListRolesPage returns a bounded page of roles inside the caller's active scope
// ordered by (name ASC, role_id ASC). Cursors are bound to the active scope.
func (m *Manager) ListRolesPage(ctx context.Context, req paging.PageRequest) (paging.PageResult[Role], error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return paging.PageResult[Role]{}, err
	}
	b, _ := scope.Current(ctx)
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Role]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().
		Add("module", "policy.roles").
		Add("tenant", b.Ref.TenantID).
		Add("scope_kind", b.Ref.Kind).
		Add("scope_id", b.Ref.ID).
		Digest()
	var after *RoleCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[RoleCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[Role]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
			return paging.PageResult[Role]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		after = &cur
	}
	encode := func(last Role) (string, error) {
		return paging.EncodeCursor(RoleCursor{Name: last.Name, ID: last.ID}, binding, nil)
	}
	if ps, ok := m.store.(PagedGrantStore); ok {
		fetched, total, err := ps.ListRolesPage(ctx, RolePageQuery{
			Target: b.Ref,
			Limit:  norm.FetchLimit(),
			Offset: norm.Offset,
			After:  after,
		})
		if err != nil {
			return paging.PageResult[Role]{}, err
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := m.store.ListRoles(ctx, b.Ref)
	if err != nil {
		return paging.PageResult[Role]{}, err
	}
	var afterFn func(Role) bool
	if after != nil {
		afterFn = func(r Role) bool {
			return r.Name > after.Name || (r.Name == after.Name && r.ID > after.ID)
		}
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

// RoleHolderCounts returns the number of assigned principals per role ID in the active scope.
func (m *Manager) RoleHolderCounts(ctx context.Context) (map[string]int, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return m.store.RoleHolderCounts(ctx, b.Ref)
}

// RoleHolders lists all principals assigned to roleID inside the caller's active scope.
func (m *Manager) RoleHolders(ctx context.Context, roleID string) ([]scope.PrincipalRef, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return m.store.RoleHolders(ctx, b.Ref, roleID)
}

// ListRoleAssignments returns all role assignments inside the caller's active scope.
func (m *Manager) ListRoleAssignments(ctx context.Context) ([]RoleAssignment, error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return nil, err
	}
	b, _ := scope.Current(ctx)
	return m.store.ListRoleAssignments(ctx, b.Ref)
}

// ListRoleAssignmentsPage returns a bounded page of role assignments inside the
// caller's active scope ordered by (role_id, principal_kind, principal_id, origin).
func (m *Manager) ListRoleAssignmentsPage(ctx context.Context, req paging.PageRequest) (paging.PageResult[RoleAssignment], error) {
	if err := Require(ctx, m.authorizer, m.readPerm, nil); err != nil {
		return paging.PageResult[RoleAssignment]{}, err
	}
	b, _ := scope.Current(ctx)
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[RoleAssignment]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().
		Add("module", "policy.role_assignments").
		Add("tenant", b.Ref.TenantID).
		Add("scope_kind", b.Ref.Kind).
		Add("scope_id", b.Ref.ID).
		Digest()
	var after *RoleAssignmentCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[RoleAssignmentCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[RoleAssignment]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if cur.RoleID == "" || cur.PrincipalKind == "" || cur.PrincipalID == "" {
			return paging.PageResult[RoleAssignment]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		after = &cur
	}
	encode := func(last RoleAssignment) (string, error) {
		return paging.EncodeCursor(RoleAssignmentCursor{
			RoleID:        last.RoleID,
			PrincipalKind: last.Principal.Kind,
			PrincipalID:   last.Principal.ID,
			Origin:        last.Origin,
		}, binding, nil)
	}
	if ps, ok := m.store.(PagedGrantStore); ok {
		fetched, total, err := ps.ListRoleAssignmentsPage(ctx, RoleAssignmentPageQuery{
			Target: b.Ref,
			Limit:  norm.FetchLimit(),
			Offset: norm.Offset,
			After:  after,
		})
		if err != nil {
			return paging.PageResult[RoleAssignment]{}, err
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := m.store.ListRoleAssignments(ctx, b.Ref)
	if err != nil {
		return paging.PageResult[RoleAssignment]{}, err
	}
	var afterFn func(RoleAssignment) bool
	if after != nil {
		afterFn = func(a RoleAssignment) bool {
			return compareAssignmentAfter(a, *after)
		}
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

// AssignRole assigns an existing scope role to a principal.
func (m *Manager) AssignRole(ctx context.Context, principal scope.PrincipalRef, roleID string) error {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	return m.store.AssignRole(ctx, RoleAssignment{
		Scope:     b.Ref,
		Principal: principal,
		RoleID:    roleID,
	})
}

// UnassignRole removes a role assignment from a principal inside the active scope.
func (m *Manager) UnassignRole(ctx context.Context, principal scope.PrincipalRef, roleID string) error {
	if err := Require(ctx, m.authorizer, m.managePerm, nil); err != nil {
		return err
	}
	b, _ := scope.Current(ctx)
	return m.store.UnassignRole(ctx, b.Ref, principal, roleID)
}

func (m *Manager) requireTenantScope(ctx context.Context, perm string) (scope.ScopeBinding, error) {
	if m == nil || m.templateStore == nil {
		return scope.ScopeBinding{}, ErrInvalid
	}
	if err := Require(ctx, m.authorizer, perm, nil); err != nil {
		return scope.ScopeBinding{}, err
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.Kind != "tenant" {
		return scope.ScopeBinding{}, fmt.Errorf("%w: role templates must be managed from tenant scope", scope.ErrDenied)
	}
	return b, nil
}

// CreateRoleTemplate creates a tenant-scoped role template for targetScopeKind.
func (m *Manager) CreateRoleTemplate(ctx context.Context, targetScopeKind, id, name, description string) (RoleTemplate, error) {
	b, err := m.requireTenantScope(ctx, m.managePerm)
	if err != nil {
		return RoleTemplate{}, err
	}
	return m.templateStore.CreateRoleTemplate(ctx, RoleTemplate{
		TenantID:        b.Ref.TenantID,
		TargetScopeKind: targetScopeKind,
		ID:              id,
		Name:            name,
		Description:     description,
		IsStatic:        false,
	})
}

// UpdateRoleTemplate updates a tenant-scoped role template with optimistic locking.
func (m *Manager) UpdateRoleTemplate(ctx context.Context, targetScopeKind, id, name, description string, expectedVersion int64) (RoleTemplate, error) {
	b, err := m.requireTenantScope(ctx, m.managePerm)
	if err != nil {
		return RoleTemplate{}, err
	}
	return m.templateStore.UpdateRoleTemplate(ctx, RoleTemplate{
		TenantID:        b.Ref.TenantID,
		TargetScopeKind: targetScopeKind,
		ID:              id,
		Name:            name,
		Description:     description,
	}, expectedVersion)
}

// DeleteRoleTemplate deletes a non-static tenant-scoped role template and its grants.
func (m *Manager) DeleteRoleTemplate(ctx context.Context, targetScopeKind, roleID string) error {
	b, err := m.requireTenantScope(ctx, m.managePerm)
	if err != nil {
		return err
	}
	return m.templateStore.DeleteRoleTemplate(ctx, b.Ref.TenantID, targetScopeKind, roleID)
}

// GetRoleTemplate retrieves one tenant-scoped role template.
func (m *Manager) GetRoleTemplate(ctx context.Context, targetScopeKind, roleID string) (RoleTemplate, error) {
	b, err := m.requireTenantScope(ctx, m.readPerm)
	if err != nil {
		return RoleTemplate{}, err
	}
	return m.templateStore.GetRoleTemplate(ctx, b.Ref.TenantID, targetScopeKind, roleID)
}

// ListRoleTemplates lists tenant-scoped role templates for targetScopeKind.
func (m *Manager) ListRoleTemplates(ctx context.Context, targetScopeKind string) ([]RoleTemplate, error) {
	b, err := m.requireTenantScope(ctx, m.readPerm)
	if err != nil {
		return nil, err
	}
	return m.templateStore.ListRoleTemplates(ctx, b.Ref.TenantID, targetScopeKind)
}

// SetTemplateGrant sets a permission grant on a tenant-scoped role template,
// validating permission applicability against targetScopeKind (not tenant).
func (m *Manager) SetTemplateGrant(ctx context.Context, targetScopeKind, roleID, permission string, decision Decision) error {
	b, err := m.requireTenantScope(ctx, m.managePerm)
	if err != nil {
		return err
	}
	if err := ValidateScopeKind(targetScopeKind); err != nil {
		return err
	}
	if err := m.registry.ValidateForScope(permission, targetScopeKind); err != nil {
		return err
	}
	if _, err := m.templateStore.GetRoleTemplate(ctx, b.Ref.TenantID, targetScopeKind, roleID); err != nil {
		return err
	}
	return m.templateStore.SetTemplateGrant(ctx, RoleTemplateGrant{
		TenantID:        b.Ref.TenantID,
		TargetScopeKind: targetScopeKind,
		RoleID:          roleID,
		Permission:      permission,
		Decision:        decision,
	})
}

// ListTemplateGrants lists permission grants on a tenant-scoped role template.
func (m *Manager) ListTemplateGrants(ctx context.Context, targetScopeKind, roleID string) ([]RoleTemplateGrant, error) {
	b, err := m.requireTenantScope(ctx, m.readPerm)
	if err != nil {
		return nil, err
	}
	return m.templateStore.ListTemplateGrants(ctx, b.Ref.TenantID, targetScopeKind, roleID)
}
