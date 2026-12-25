package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	// ErrInvalid indicates a malformed permission definition, role, or grant request.
	ErrInvalid = errors.New("POLICY_INVALID")
	// ErrNotFound indicates a requested role or permission resource does not exist.
	ErrNotFound = errors.New("POLICY_NOT_FOUND")
	// ErrConflict indicates a duplicate name/code or optimistic lock version mismatch.
	ErrConflict = errors.New("POLICY_CONFLICT")
	// ErrUndefinedPermission indicates a permission code is not declared in the Registry.
	ErrUndefinedPermission = errors.New("POLICY_UNDEFINED_PERMISSION")
	// ErrRoleInUse indicates a role cannot be deleted while principals are assigned to it.
	ErrRoleInUse = errors.New("POLICY_ROLE_IN_USE")
	// ErrStaticRole indicates a built-in static role cannot be renamed or deleted.
	ErrStaticRole = errors.New("POLICY_STATIC_ROLE")
)

const (
	// PermissionPermissionsRead authorizes reading permission definitions, grants, and roles.
	PermissionPermissionsRead = "permissions.read"
	// PermissionPermissionsManage authorizes mutating roles, assignments, and grants.
	PermissionPermissionsManage = "permissions.manage"
)

// PermissionGroup organizes related PermissionDefinitions for admin UIs and documentation.
type PermissionGroup struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	Description string `json:"description,omitempty"`
}

// PermissionDefinition declares one authoritative permission code, its logical
// group, optional parent permission in a hierarchy, and optional allowed scope kinds.
// panGOlin permissions are always deny-by-default.
type PermissionDefinition struct {
	Code              string   `json:"code"`
	Group             string   `json:"group"`
	Parent            string   `json:"parent,omitempty"`
	DisplayName       string   `json:"display_name,omitempty"`
	Description       string   `json:"description,omitempty"`
	AllowedScopeKinds []string `json:"allowed_scope_kinds,omitempty"`
}

// AllowsScopeKind reports whether this permission may be granted or evaluated
// inside scopeKind. Empty AllowedScopeKinds permits any valid scope kind.
func (d PermissionDefinition) AllowsScopeKind(scopeKind string) bool {
	if scopeKind == "" {
		return false
	}
	if len(d.AllowedScopeKinds) == 0 {
		return true
	}
	return slices.Contains(d.AllowedScopeKinds, scopeKind)
}

func (d PermissionDefinition) clone() PermissionDefinition {
	out := d
	if len(d.AllowedScopeKinds) > 0 {
		out.AllowedScopeKinds = append([]string(nil), d.AllowedScopeKinds...)
	}
	return out
}

// DefinitionProvider is implemented by modules to declare their permission codes
// during composition startup so undefined codes fail fast before serving traffic.
type DefinitionProvider interface {
	DefinePermissions(*DefinitionBuilder) error
}

// DefinitionProviderFunc adapts a function to DefinitionProvider.
type DefinitionProviderFunc func(*DefinitionBuilder) error

func (f DefinitionProviderFunc) DefinePermissions(b *DefinitionBuilder) error { return f(b) }

// RegisterManagementPermissions declares the built-in permission management codes.
func RegisterManagementPermissions(b *DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(PermissionGroup{
		Name:        "permissions",
		DisplayName: "Permissions & Roles",
		Description: "Manage custom roles, role assignments, and permission grants.",
	})
	b.Add(PermissionDefinition{
		Code:        PermissionPermissionsRead,
		Group:       "permissions",
		DisplayName: "Read Permissions",
		Description: "Inspect permission definitions, roles, and grants.",
	})
	b.Add(PermissionDefinition{
		Code:        PermissionPermissionsManage,
		Group:       "permissions",
		Parent:      PermissionPermissionsRead,
		DisplayName: "Manage Permissions",
		Description: "Create or update custom roles and modify permission grants.",
	})
	return nil
}

// ScopeKindExtension records an explicit startup-time extension of an existing
// permission definition's AllowedScopeKinds to support late-added custom kinds.
type ScopeKindExtension struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}

// DefinitionBuilder collects groups and permission definitions before freezing
// them into an immutable Registry.
type DefinitionBuilder struct {
	groups     map[string]PermissionGroup
	defs       map[string]PermissionDefinition
	extensions []ScopeKindExtension
	err        error
}

// NewDefinitionBuilder creates a new builder for a permission Registry.
func NewDefinitionBuilder() *DefinitionBuilder {
	return &DefinitionBuilder{
		groups: map[string]PermissionGroup{},
		defs:   map[string]PermissionDefinition{},
	}
}

// AddGroup registers a permission group. Re-registering the exact same group name
// with empty duplicate metadata is idempotent; conflicting definitions fail Build.
func (b *DefinitionBuilder) AddGroup(g PermissionGroup) *DefinitionBuilder {
	if b == nil || b.err != nil {
		return b
	}
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		b.err = fmt.Errorf("%w: empty permission group name", ErrInvalid)
		return b
	}
	if existing, ok := b.groups[g.Name]; ok {
		if existing != g {
			b.err = fmt.Errorf("%w: duplicate permission group %q", ErrConflict, g.Name)
		}
		return b
	}
	b.groups[g.Name] = g
	return b
}

// Add registers a permission definition. Duplicate codes fail Build.
func (b *DefinitionBuilder) Add(d PermissionDefinition) *DefinitionBuilder {
	if b == nil || b.err != nil {
		return b
	}
	d.Code = strings.TrimSpace(d.Code)
	d.Group = strings.TrimSpace(d.Group)
	d.Parent = strings.TrimSpace(d.Parent)
	if d.Code == "" || d.Group == "" {
		b.err = fmt.Errorf("%w: permission code and group are required", ErrInvalid)
		return b
	}
	if d.Parent == d.Code {
		b.err = fmt.Errorf("%w: permission %q cannot be its own parent", ErrInvalid, d.Code)
		return b
	}
	if _, exists := b.defs[d.Code]; exists {
		b.err = fmt.Errorf("%w: duplicate permission %q", ErrConflict, d.Code)
		return b
	}
	cleanedKinds := make([]string, 0, len(d.AllowedScopeKinds))
	for _, k := range d.AllowedScopeKinds {
		k = strings.TrimSpace(k)
		if k == "" {
			b.err = fmt.Errorf("%w: empty scope kind in permission %q", ErrInvalid, d.Code)
			return b
		}
		if !slices.Contains(cleanedKinds, k) {
			cleanedKinds = append(cleanedKinds, k)
		}
	}
	slices.Sort(cleanedKinds)
	d.AllowedScopeKinds = cleanedKinds
	if _, ok := b.groups[d.Group]; !ok {
		b.groups[d.Group] = PermissionGroup{Name: d.Group}
	}
	b.defs[d.Code] = d.clone()
	return b
}

// ExtendScopeKinds explicitly appends kind to AllowedScopeKinds for each
// matching permission code or permission group name (for late-added custom
// hierarchies without modifying upstream modules). Definitions with empty
// AllowedScopeKinds already accept every scope kind and remain unrestricted.
func (b *DefinitionBuilder) ExtendScopeKinds(kind string, codesOrGroups ...string) *DefinitionBuilder {
	if b == nil || b.err != nil {
		return b
	}
	kind = strings.TrimSpace(kind)
	if kind == "" || kind == "*" || len(codesOrGroups) == 0 {
		b.err = fmt.Errorf("%w: ExtendScopeKinds requires non-empty kind and targets", ErrInvalid)
		return b
	}
	for _, target := range codesOrGroups {
		target = strings.TrimSpace(target)
		if target == "" {
			b.err = fmt.Errorf("%w: empty target in ExtendScopeKinds", ErrInvalid)
			return b
		}
		matched := false
		if def, ok := b.defs[target]; ok {
			matched = true
			if len(def.AllowedScopeKinds) > 0 && !slices.Contains(def.AllowedScopeKinds, kind) {
				def.AllowedScopeKinds = append(def.AllowedScopeKinds, kind)
				slices.Sort(def.AllowedScopeKinds)
				b.defs[target] = def
				b.extensions = append(b.extensions, ScopeKindExtension{Kind: kind, Code: target})
			}
		}
		if _, isGroup := b.groups[target]; isGroup {
			matched = true
			for code, def := range b.defs {
				if def.Group == target && len(def.AllowedScopeKinds) > 0 && !slices.Contains(def.AllowedScopeKinds, kind) {
					def.AllowedScopeKinds = append(def.AllowedScopeKinds, kind)
					slices.Sort(def.AllowedScopeKinds)
					b.defs[code] = def
					b.extensions = append(b.extensions, ScopeKindExtension{Kind: kind, Code: code})
				}
			}
		}
		if !matched {
			b.err = fmt.Errorf("%w: ExtendScopeKinds target %q matches no permission code or group", ErrUndefinedPermission, target)
			return b
		}
	}
	return b
}

// Register invokes each provider against the builder.
func (b *DefinitionBuilder) Register(providers ...DefinitionProvider) error {
	if b == nil {
		return ErrInvalid
	}
	for _, p := range providers {
		if p == nil {
			return fmt.Errorf("%w: nil DefinitionProvider", ErrInvalid)
		}
		if err := p.DefinePermissions(b); err != nil {
			b.err = err
			return err
		}
		if b.err != nil {
			return b.err
		}
	}
	return b.err
}

// Build validates all references, detects cycles, checks scope-kind compatibility
// across parent-child chains, and returns an immutable Registry.
func (b *DefinitionBuilder) Build() (*Registry, error) {
	if b == nil {
		return nil, ErrInvalid
	}
	if b.err != nil {
		return nil, b.err
	}
	defs := make(map[string]PermissionDefinition, len(b.defs))
	children := make(map[string][]string, len(b.defs))
	for code, def := range b.defs {
		defs[code] = def.clone()
		if def.Parent != "" {
			if _, ok := b.defs[def.Parent]; !ok {
				return nil, fmt.Errorf("%w: permission %q references unknown parent %q", ErrUndefinedPermission, code, def.Parent)
			}
			children[def.Parent] = append(children[def.Parent], code)
		}
	}
	// Detect cycles and validate parent-child scope-kind compatibility.
	ancestors := make(map[string][]string, len(defs))
	for code := range defs {
		visited := map[string]bool{code: true}
		var chain []string
		curr := defs[code].Parent
		for curr != "" {
			if visited[curr] {
				return nil, fmt.Errorf("%w: permission hierarchy cycle involving %q", ErrInvalid, code)
			}
			visited[curr] = true
			chain = append(chain, curr)
			parentDef := defs[curr]
			if len(parentDef.AllowedScopeKinds) > 0 {
				if len(defs[code].AllowedScopeKinds) == 0 {
					return nil, fmt.Errorf("%w: child permission %q must restrict AllowedScopeKinds to match parent %q", ErrInvalid, code, curr)
				}
				for _, sk := range defs[code].AllowedScopeKinds {
					if !parentDef.AllowsScopeKind(sk) {
						return nil, fmt.Errorf("%w: child permission %q allows scope kind %q not permitted by parent %q", ErrInvalid, code, sk, curr)
					}
				}
			}
			curr = parentDef.Parent
		}
		ancestors[code] = chain
	}
	groups := make([]PermissionGroup, 0, len(b.groups))
	for _, g := range b.groups {
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b PermissionGroup) int {
		return strings.Compare(a.Name, b.Name)
	})
	codes := make([]string, 0, len(defs))
	for code := range defs {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	for parent, list := range children {
		slices.Sort(list)
		children[parent] = list
	}
	exts := make([]ScopeKindExtension, len(b.extensions))
	copy(exts, b.extensions)
	slices.SortFunc(exts, func(a, c ScopeKindExtension) int {
		if cmp := strings.Compare(a.Kind, c.Kind); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Code, c.Code)
	})
	return &Registry{
		groups:     groups,
		defs:       defs,
		codes:      codes,
		ancestors:  ancestors,
		children:   children,
		extensions: exts,
	}, nil
}

// Registry is an immutable, validated catalog of all declared permissions.
type Registry struct {
	groups     []PermissionGroup
	defs       map[string]PermissionDefinition
	codes      []string
	ancestors  map[string][]string
	children   map[string][]string
	extensions []ScopeKindExtension
}

// ScopeKindExtensions returns the audited list of explicit ExtendScopeKinds
// additions recorded when the Registry was built.
func (r *Registry) ScopeKindExtensions() []ScopeKindExtension {
	if r == nil || len(r.extensions) == 0 {
		return nil
	}
	out := make([]ScopeKindExtension, len(r.extensions))
	copy(out, r.extensions)
	return out
}

// NewRegistry builds a validated Registry directly from providers.
func NewRegistry(providers ...DefinitionProvider) (*Registry, error) {
	b := NewDefinitionBuilder()
	if err := b.Register(providers...); err != nil {
		return nil, err
	}
	return b.Build()
}

// Get returns the PermissionDefinition for code if declared.
func (r *Registry) Get(code string) (PermissionDefinition, bool) {
	if r == nil {
		return PermissionDefinition{}, false
	}
	d, ok := r.defs[code]
	if !ok {
		return PermissionDefinition{}, false
	}
	return d.clone(), true
}

// Has reports whether code is declared in the registry.
func (r *Registry) Has(code string) bool {
	if r == nil {
		return false
	}
	_, ok := r.defs[code]
	return ok
}

// ValidateCode verifies that code is declared in the registry.
func (r *Registry) ValidateCode(code string) error {
	if r == nil || !r.Has(code) {
		return fmt.Errorf("%w: %q", ErrUndefinedPermission, code)
	}
	return nil
}

// ValidateCodes verifies at startup that every required permission code declared
// by modules, handlers, or policies exists in the registry.
func (r *Registry) ValidateCodes(codes ...string) error {
	var missing []string
	for _, code := range codes {
		if !r.Has(code) {
			missing = append(missing, code)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("%w: %s", ErrUndefinedPermission, strings.Join(missing, ", "))
	}
	return nil
}

// ValidateForScope verifies that code is declared and applicable to scopeKind.
func (r *Registry) ValidateForScope(code, scopeKind string) error {
	d, ok := r.Get(code)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUndefinedPermission, code)
	}
	if !d.AllowsScopeKind(scopeKind) {
		return fmt.Errorf("%w: permission %q is not applicable to scope kind %q", ErrInvalid, code, scopeKind)
	}
	return nil
}

// Ancestors returns the ordered parent chain for code (immediate parent first).
func (r *Registry) Ancestors(code string) []string {
	if r == nil {
		return nil
	}
	chain := r.ancestors[code]
	if len(chain) == 0 {
		return nil
	}
	return append([]string(nil), chain...)
}

// Children returns the direct child definitions of code sorted by Code.
func (r *Registry) Children(code string) []PermissionDefinition {
	if r == nil {
		return nil
	}
	names := r.children[code]
	out := make([]PermissionDefinition, 0, len(names))
	for _, name := range names {
		out = append(out, r.defs[name].clone())
	}
	return out
}

// Groups returns all registered permission groups sorted by Name.
func (r *Registry) Groups() []PermissionGroup {
	if r == nil {
		return nil
	}
	return append([]PermissionGroup(nil), r.groups...)
}

// All returns all registered permission definitions sorted by Code.
func (r *Registry) All() []PermissionDefinition {
	if r == nil {
		return nil
	}
	out := make([]PermissionDefinition, 0, len(r.codes))
	for _, code := range r.codes {
		out = append(out, r.defs[code].clone())
	}
	return out
}

// Codes returns all declared permission codes sorted lexicographically.
// Pass the result to archguard.Config.DefinedPermissions for static verification.
func (r *Registry) Codes() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.codes...)
}
