// Package scim implements pure-stdlib RFC 7643 / RFC 7644 SCIM 2.0 inbound
// enterprise directory provisioning with Entra ID / Okta PATCH compatibility,
// allowlisted indexed filters, origin-scoped role synchronization via
// policy.GrantStore.SyncOriginRoles, and atomic full-chain deprovisioning.
package scim

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/security/policy"
)

var (
	ErrInvalid            = errors.New("SCIM_INVALID")
	ErrInvalidFilter      = errors.New("SCIM_INVALID_FILTER")
	ErrInvalidSyntax      = errors.New("SCIM_INVALID_SYNTAX")
	ErrMutability         = errors.New("SCIM_MUTABILITY")
	ErrNotFound           = errors.New("SCIM_NOT_FOUND")
	ErrConflict           = errors.New("SCIM_CONFLICT")
	ErrPreconditionFailed = errors.New("SCIM_PRECONDITION_FAILED")
	ErrVersionConflict    = fmt.Errorf("%w: resource version changed", ErrConflict)
	ErrTooMany            = errors.New("SCIM_TOO_MANY")
)

const (
	// PermissionProvision guards all inbound SCIM 2.0 provisioning endpoints.
	PermissionProvision = "scim.provision"

	MediaTypeSCIM = "application/scim+json; charset=utf-8"

	SchemaUser           = "urn:ietf:params:scim:schemas:core:2.0:User"
	SchemaEnterpriseUser = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	SchemaGroup          = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SchemaListResponse   = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SchemaPatchOp        = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SchemaError          = "urn:ietf:params:scim:api:messages:2.0:Error"
	SchemaSPConfig       = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	SchemaResourceType   = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	SchemaDefinitionURN  = "urn:ietf:params:scim:schemas:core:2.0:Schema"
)

// RegisterPermissions declares scim.provision in a policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "scim",
		DisplayName: "SCIM Directory Provisioning",
		Description: "Synchronize enterprise users, groups, and immediate offboarding revocations via SCIM 2.0.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionProvision,
		Group:       "scim",
		DisplayName: "Provision SCIM Users & Groups",
	})
	return nil
}

// ExternalGrantRevoker is satisfied directly by *modules/oidcserver.Server.
type ExternalGrantRevoker interface {
	RevokeSubjectGrants(ctx context.Context, subject, reason string) (int, error)
}

// APIKeyRevoker is satisfied directly by *modules/apikey.Service.
type APIKeyRevoker interface {
	RevokeCreatorBoundByUser(ctx context.Context, tenantID, userID, reason string) (int, error)
}

// Meta carries RFC 7643 resource metadata.
type Meta struct {
	ResourceType string     `json:"resourceType,omitempty"`
	Created      *time.Time `json:"created,omitempty"`
	LastModified *time.Time `json:"lastModified,omitempty"`
	Location     string     `json:"location,omitempty"`
	Version      string     `json:"version,omitempty"`
}

// NameValue models RFC 7643 User.name.
type NameValue struct {
	Formatted  string `json:"formatted,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
}

// EmailValue models one entry in RFC 7643 User.emails.
type EmailValue struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// ManagerRef models EnterpriseUser.manager.
type ManagerRef struct {
	Value       string `json:"value,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// EnterpriseUser models the RFC 7643 enterprise user extension.
type EnterpriseUser struct {
	EmployeeNumber string      `json:"employeeNumber,omitempty"`
	CostCenter     string      `json:"costCenter,omitempty"`
	Organization   string      `json:"organization,omitempty"`
	Division       string      `json:"division,omitempty"`
	Department     string      `json:"department,omitempty"`
	Manager        *ManagerRef `json:"manager,omitempty"`
}

// UserResource models an RFC 7643 SCIM User resource.
type UserResource struct {
	Schemas        []string        `json:"schemas"`
	ID             string          `json:"id"`
	ExternalID     string          `json:"externalId,omitempty"`
	UserName       string          `json:"userName"`
	Name           NameValue       `json:"name,omitempty"`
	DisplayName    string          `json:"displayName,omitempty"`
	Emails         []EmailValue    `json:"emails,omitempty"`
	Active         *bool           `json:"active,omitempty"`
	EnterpriseUser *EnterpriseUser `json:"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User,omitempty"`
	Meta           Meta            `json:"meta,omitempty"`

	// Internal linkage to modules/identity.Account (excluded from SCIM JSON).
	TenantID  string `json:"-"`
	AccountID string `json:"-"`
	Version   int64  `json:"-"`
}

// IsActive returns whether the user is active (RFC 7643 defaults omitted active to true).
func (u UserResource) IsActive() bool {
	if u.Active == nil {
		return true
	}
	return *u.Active
}

// PrimaryEmail returns the primary email, or the first email if none is marked primary.
func (u UserResource) PrimaryEmail() string {
	for _, e := range u.Emails {
		if e.Primary && strings.TrimSpace(e.Value) != "" {
			return strings.TrimSpace(e.Value)
		}
	}
	for _, e := range u.Emails {
		if strings.TrimSpace(e.Value) != "" {
			return strings.TrimSpace(e.Value)
		}
	}
	return ""
}

// GroupMember models one entry in RFC 7643 Group.members.
type GroupMember struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
}

// GroupResource models an RFC 7643 SCIM Group resource.
type GroupResource struct {
	Schemas     []string      `json:"schemas"`
	ID          string        `json:"id"`
	ExternalID  string        `json:"externalId,omitempty"`
	DisplayName string        `json:"displayName"`
	Members     []GroupMember `json:"members,omitempty"`
	Meta        Meta          `json:"meta,omitempty"`

	TenantID string   `json:"-"`
	RoleIDs  []string `json:"-"`
	Version  int64    `json:"-"`
}

// ListResponse wraps paginated RFC 7644 query results.
type ListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    any      `json:"Resources"`
}

// PatchOperation models one entry in an RFC 7644 PatchOp payload.
type PatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path,omitempty"`
	Value any    `json:"value,omitempty"`
}

// PatchOp models an RFC 7644 PATCH request body.
type PatchOp struct {
	Schemas    []string         `json:"schemas"`
	Operations []PatchOperation `json:"Operations"`
}

// ErrorResponse models an RFC 7644 SCIM error body.
type ErrorResponse struct {
	Schemas  []string `json:"schemas"`
	Status   string   `json:"status"`
	SCIMType string   `json:"scimType,omitempty"`
	Detail   string   `json:"detail,omitempty"`
}

// ServiceProviderConfig models the RFC 7644 discovery document.
type ServiceProviderConfig struct {
	Schemas        []string        `json:"schemas"`
	Patch          SupportFlag     `json:"patch"`
	Bulk           BulkSupportFlag `json:"bulk"`
	Filter         FilterSupport   `json:"filter"`
	ChangePassword SupportFlag     `json:"changePassword"`
	Sort           SupportFlag     `json:"sort"`
	ETag           SupportFlag     `json:"etag"`
}

type SupportFlag struct {
	Supported bool `json:"supported"`
}

type BulkSupportFlag struct {
	Supported      bool `json:"supported"`
	MaxOperations  int  `json:"maxOperations"`
	MaxPayloadSize int  `json:"maxPayloadSize"`
}

type FilterSupport struct {
	Supported  bool `json:"supported"`
	MaxResults int  `json:"maxResults"`
}

// ResourceType models an RFC 7644 ResourceType entry.
type ResourceType struct {
	Schemas  []string `json:"schemas"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Endpoint string   `json:"endpoint"`
	Schema   string   `json:"schema"`
}

// SchemaDefinition models an RFC 7643 Schema discovery entry.
type SchemaDefinition struct {
	Schemas     []string `json:"schemas"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
}

// ListQuery specifies a validated filter and 1-based RFC 7644 pagination window.
type ListQuery struct {
	Filter     FilterExpr
	StartIndex int // 1-based
	Count      int
}

// Store persists tenant-isolated SCIM Users and Groups.
type Store interface {
	CreateUser(ctx context.Context, u UserResource) error
	GetUser(ctx context.Context, tenantID, id string) (UserResource, bool, error)
	UpdateUser(ctx context.Context, u UserResource, expectedVersion int64) error
	// DeleteUser reserves the expected version before calling deprovision.
	// A failed deprovision must leave the resource intact.
	DeleteUser(ctx context.Context, tenantID, id string, expectedVersion int64, deprovision func() error) error
	ListUsers(ctx context.Context, tenantID string, q ListQuery) ([]UserResource, int, error)

	CreateGroup(ctx context.Context, g GroupResource) error
	GetGroup(ctx context.Context, tenantID, id string) (GroupResource, bool, error)
	UpdateGroup(ctx context.Context, g GroupResource, expectedVersion int64) error
	DeleteGroup(ctx context.Context, tenantID, id string, expectedVersion int64) error
	ListGroups(ctx context.Context, tenantID string, q ListQuery) ([]GroupResource, int, error)

	ListUserGroups(ctx context.Context, tenantID, userID string) ([]GroupResource, error)
	RemoveUserFromAllGroups(ctx context.Context, tenantID, userID string) error
}

// MemoryStore is a concurrency-safe in-memory SCIM Store for tests and embedded use.
type MemoryStore struct {
	mu       sync.RWMutex
	users    map[string]UserResource
	deleting map[string]bool
	groups   map[string]GroupResource
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users:  map[string]UserResource{},
		groups: map[string]GroupResource{},
	}
}

func sk(tenantID, id string) string { return tenantID + "\x00" + id }

func cloneUser(u UserResource) UserResource {
	cp := u
	cp.Schemas = slices.Clone(u.Schemas)
	cp.Emails = slices.Clone(u.Emails)
	if u.Active != nil {
		b := *u.Active
		cp.Active = &b
	}
	if u.EnterpriseUser != nil {
		eu := *u.EnterpriseUser
		if u.EnterpriseUser.Manager != nil {
			mgr := *u.EnterpriseUser.Manager
			eu.Manager = &mgr
		}
		cp.EnterpriseUser = &eu
	}
	return cp
}

func cloneGroup(g GroupResource) GroupResource {
	cp := g
	cp.Schemas = slices.Clone(g.Schemas)
	cp.Members = slices.Clone(g.Members)
	cp.RoleIDs = slices.Clone(g.RoleIDs)
	return cp
}

func (m *MemoryStore) CreateUser(_ context.Context, u UserResource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.users[sk(u.TenantID, u.ID)]; exists {
		return ErrConflict
	}
	for _, ex := range m.users {
		if ex.TenantID == u.TenantID && strings.EqualFold(ex.UserName, u.UserName) {
			return ErrConflict
		}
	}
	m.users[sk(u.TenantID, u.ID)] = cloneUser(u)
	return nil
}

func (m *MemoryStore) GetUser(_ context.Context, tenantID, id string) (UserResource, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[sk(tenantID, id)]
	if !ok {
		return UserResource{}, false, nil
	}
	return cloneUser(u), true, nil
}

func (m *MemoryStore) UpdateUser(_ context.Context, u UserResource, expectedVersion int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := sk(u.TenantID, u.ID)
	cur, ok := m.users[k]
	if !ok || m.deleting[k] || cur.Version != expectedVersion {
		return ErrVersionConflict
	}
	for okID, ex := range m.users {
		if okID != k && ex.TenantID == u.TenantID && strings.EqualFold(ex.UserName, u.UserName) {
			return ErrConflict
		}
	}
	m.users[k] = cloneUser(u)
	return nil
}

func (m *MemoryStore) DeleteUser(_ context.Context, tenantID, id string, version int64, cleanup func() error) error {
	k := sk(tenantID, id)
	m.mu.Lock()
	cur, ok := m.users[k]
	if !ok || cur.Version != version || m.deleting[k] {
		m.mu.Unlock()
		return ErrVersionConflict
	}
	if m.deleting == nil {
		m.deleting = make(map[string]bool)
	}
	m.deleting[k] = true
	m.mu.Unlock()
	// The callback can call other Store methods. Never call it under the mutex.
	defer func() { m.mu.Lock(); delete(m.deleting, k); m.mu.Unlock() }()
	if cleanup != nil {
		if err := cleanup(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	delete(m.users, k)
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) ListUsers(_ context.Context, tenantID string, q ListQuery) ([]UserResource, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matched []UserResource
	for _, u := range m.users {
		if u.TenantID != tenantID {
			continue
		}
		if q.Filter == nil || EvalUserFilter(q.Filter, u) {
			matched = append(matched, cloneUser(u))
		}
	}
	slices.SortFunc(matched, func(a, b UserResource) int {
		return strings.Compare(a.ID, b.ID)
	})
	return slicePage(matched, q.StartIndex, q.Count), len(matched), nil
}

func (m *MemoryStore) CreateGroup(_ context.Context, g GroupResource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.groups[sk(g.TenantID, g.ID)]; exists {
		return ErrConflict
	}
	for _, ex := range m.groups {
		if ex.TenantID == g.TenantID && strings.EqualFold(ex.DisplayName, g.DisplayName) {
			return ErrConflict
		}
	}
	m.groups[sk(g.TenantID, g.ID)] = cloneGroup(g)
	return nil
}

func (m *MemoryStore) GetGroup(_ context.Context, tenantID, id string) (GroupResource, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.groups[sk(tenantID, id)]
	if !ok {
		return GroupResource{}, false, nil
	}
	return cloneGroup(g), true, nil
}

func (m *MemoryStore) UpdateGroup(_ context.Context, g GroupResource, expectedVersion int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := sk(g.TenantID, g.ID)
	cur, ok := m.groups[k]
	if !ok || cur.Version != expectedVersion {
		return ErrVersionConflict
	}
	for okID, ex := range m.groups {
		if okID != k && ex.TenantID == g.TenantID && strings.EqualFold(ex.DisplayName, g.DisplayName) {
			return ErrConflict
		}
	}
	m.groups[k] = cloneGroup(g)
	return nil
}

func (m *MemoryStore) DeleteGroup(_ context.Context, tenantID, id string, expectedVersion int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := sk(tenantID, id)
	if cur, ok := m.groups[k]; !ok || cur.Version != expectedVersion {
		return ErrVersionConflict
	}
	delete(m.groups, k)
	return nil
}

func (m *MemoryStore) ListGroups(_ context.Context, tenantID string, q ListQuery) ([]GroupResource, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matched []GroupResource
	for _, g := range m.groups {
		if g.TenantID != tenantID {
			continue
		}
		if q.Filter == nil || EvalGroupFilter(q.Filter, g) {
			matched = append(matched, cloneGroup(g))
		}
	}
	slices.SortFunc(matched, func(a, b GroupResource) int {
		return strings.Compare(a.ID, b.ID)
	})
	return slicePage(matched, q.StartIndex, q.Count), len(matched), nil
}

func (m *MemoryStore) ListUserGroups(_ context.Context, tenantID, userID string) ([]GroupResource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []GroupResource
	for _, g := range m.groups {
		if g.TenantID != tenantID {
			continue
		}
		for _, mem := range g.Members {
			if mem.Value == userID {
				out = append(out, cloneGroup(g))
				break
			}
		}
	}
	return out, nil
}

func (m *MemoryStore) RemoveUserFromAllGroups(_ context.Context, tenantID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, g := range m.groups {
		if g.TenantID != tenantID {
			continue
		}
		filtered := make([]GroupMember, 0, len(g.Members))
		changed := false
		for _, mem := range g.Members {
			if mem.Value == userID {
				changed = true
				continue
			}
			filtered = append(filtered, mem)
		}
		if changed {
			g.Members = filtered
			g.Version++
			g.Meta.Version = fmt.Sprintf(`W/"%d"`, g.Version)
			m.groups[k] = g
		}
	}
	return nil
}

func slicePage[T any](items []T, startIndex, count int) []T {
	if startIndex < 1 {
		startIndex = 1
	}
	if count <= 0 || startIndex > len(items) {
		return []T{}
	}
	start := startIndex - 1
	end := start + count
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}
