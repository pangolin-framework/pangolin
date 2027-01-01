package features

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrNotFound indicates an edition or feature definition was not found.
	ErrNotFound error = featureError{code: "EDITION_NOT_FOUND", status: http.StatusNotFound}
	// ErrFeatureDisabled indicates a required toggle feature is disabled for the tenant/edition.
	ErrFeatureDisabled error = featureError{code: "FEATURE_DISABLED", status: http.StatusForbidden}
	// ErrQuotaExceeded indicates a requested numeric usage exceeds the tenant/edition quota.
	ErrQuotaExceeded error = featureError{code: "FEATURE_QUOTA_EXCEEDED", status: http.StatusForbidden}
)

type featureError struct {
	code   string
	status int
}

func (e featureError) Error() string   { return e.code }
func (e featureError) Code() string    { return e.code }
func (e featureError) HTTPStatus() int { return e.status }

const (
	PermissionEditionsRead   = "features.editions.read"
	PermissionEditionsManage = "features.editions.manage"
)

// RegisterPermissions declares edition and feature management permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "features",
		DisplayName: "Editions & Features",
		Description: "Manage SaaS editions, tenant plans, and feature overrides.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionEditionsRead,
		Group:       "features",
		DisplayName: "Read Editions & Features",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionEditionsManage,
		Group:       "features",
		DisplayName: "Manage Editions & Features",
	})
	return nil
}

// ValueKind identifies the data type of a declarative FeatureDefinition.
type ValueKind string

const (
	Toggle    ValueKind = "toggle"
	Numeric   ValueKind = "numeric"
	Selection ValueKind = "selection"
)

// Group organizes related feature definitions declared by a module.
type Group struct {
	Name           string `json:"name"`
	DisplayNameKey string `json:"display_name_key,omitempty"`
	DescriptionKey string `json:"description_key,omitempty"`
}

// FeatureDefinition declares a typed SaaS feature with default value,
// validation rules, multilingual display keys, and optional permission gate.
//
// Design rule for developers and AI agents: Min, Max, and Validator encode
// INTRINSIC DOMAIN VALIDITY BOUNDS (determined by domain know-how), such as:
//   - percentage: 0..100
//   - TCP port:   0..65535
//   - RequireQuota numeric limit: >= -1 when negative values mean unlimited
//
// Do NOT set Min/Max to today's adjustable management policy default (e.g.,
// upload size 50 MiB or scan timeout 120s), or billing/ops admins will be
// unable to adjust plans above that value without recompiling.
type FeatureDefinition struct {
	// Name is the unique feature identifier within the registry.
	Name string `json:"name"`
	// Group organizes related feature definitions declared by a module.
	Group string `json:"group"`
	// Kind selects Toggle, Numeric, or Selection.
	Kind ValueKind `json:"kind"`
	// DisplayNameKey is an optional i18n key for UI display names.
	DisplayNameKey string `json:"display_name_key,omitempty"`
	// DescriptionKey is an optional i18n key for UI descriptions.
	DescriptionKey string `json:"description_key,omitempty"`
	// DefaultValue is the baseline value when neither Edition nor Tenant sets an
	// override (unlike settings-backed Ceiling features, PlanEvaluator allows
	// Edition/Tenant overrides both above and below DefaultValue).
	DefaultValue string `json:"default_value"`
	// Min is an optional inclusive lower DOMAIN validity bound for Numeric values
	// (e.g., 0 for percentage/port, or -1 if unlimited quotas are allowed).
	Min *int64 `json:"min,omitempty"`
	// Max is an optional inclusive upper DOMAIN validity bound for Numeric values
	// (e.g., 100 for percentage, 65535 for TCP port). Do NOT hardcode adjustable
	// management policy values (like 50 MiB upload cap or 120s scan timeout) here.
	Max *int64 `json:"max,omitempty"`
	// Options lists allowed values for Selection features.
	Options []string `json:"options,omitempty"`
	// Permission optionally names a prerequisite permission checked on request-
	// scoped evaluation calls.
	Permission string `json:"permission,omitempty"`
	// Validator optionally enforces extra intrinsic domain/format invariants.
	Validator func(val string) error `json:"-"`
}

// ValidateValue verifies raw conforms to the definition's kind, bounds, and validator.
func (d FeatureDefinition) ValidateValue(raw string) error {
	switch d.Kind {
	case Toggle:
		if raw != "true" && raw != "false" {
			return fmt.Errorf("%w: toggle feature %q must be true or false", ErrInvalid, d.Name)
		}
	case Numeric:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("%w: numeric feature %q invalid integer: %v", ErrInvalid, d.Name, err)
		}
		if d.Min != nil && n < *d.Min {
			return fmt.Errorf("%w: numeric feature %q value %d below min %d", ErrInvalid, d.Name, n, *d.Min)
		}
		if d.Max != nil && n > *d.Max {
			return fmt.Errorf("%w: numeric feature %q value %d above max %d", ErrInvalid, d.Name, n, *d.Max)
		}
	case Selection:
		if !slices.Contains(d.Options, raw) {
			return fmt.Errorf("%w: selection feature %q value %q not in allowed options", ErrInvalid, d.Name, raw)
		}
	default:
		return ErrInvalid
	}
	if d.Validator != nil {
		if err := d.Validator(raw); err != nil {
			return errors.Join(ErrInvalid, err)
		}
	}
	return nil
}

// Registry holds immutable, validated feature groups and definitions.
type Registry struct {
	groups map[string]Group
	defs   map[string]FeatureDefinition
}

// DefinitionBuilder collects module feature groups and definitions before sealing.
type DefinitionBuilder struct {
	groups []Group
	defs   []FeatureDefinition
}

// NewDefinitionBuilder creates a new feature DefinitionBuilder.
func NewDefinitionBuilder() *DefinitionBuilder {
	return &DefinitionBuilder{}
}

func (b *DefinitionBuilder) AddGroup(g Group) *DefinitionBuilder {
	b.groups = append(b.groups, g)
	return b
}

func (b *DefinitionBuilder) Add(d FeatureDefinition) *DefinitionBuilder {
	b.defs = append(b.defs, d)
	return b
}

// Build validates all registered groups, definitions, and defaults and seals a Registry.
func (b *DefinitionBuilder) Build() (*Registry, error) {
	reg := &Registry{
		groups: make(map[string]Group, len(b.groups)),
		defs:   make(map[string]FeatureDefinition, len(b.defs)),
	}
	for _, g := range b.groups {
		if strings.TrimSpace(g.Name) != g.Name || g.Name == "" {
			return nil, fmt.Errorf("%w: invalid feature group name", ErrInvalid)
		}
		if _, dup := reg.groups[g.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate feature group %q", ErrInvalid, g.Name)
		}
		reg.groups[g.Name] = g
	}
	for _, d := range b.defs {
		if strings.TrimSpace(d.Name) != d.Name || d.Name == "" {
			return nil, fmt.Errorf("%w: invalid feature name", ErrInvalid)
		}
		if _, dup := reg.defs[d.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate feature %q", ErrInvalid, d.Name)
		}
		if d.Group == "" {
			return nil, fmt.Errorf("%w: feature %q missing group", ErrInvalid, d.Name)
		}
		if _, ok := reg.groups[d.Group]; !ok {
			return nil, fmt.Errorf("%w: feature %q references unknown group %q", ErrInvalid, d.Name, d.Group)
		}
		if d.Kind == Selection && len(d.Options) == 0 {
			return nil, fmt.Errorf("%w: selection feature %q requires options", ErrInvalid, d.Name)
		}
		d.Options = slices.Clone(d.Options)
		if err := d.ValidateValue(d.DefaultValue); err != nil {
			return nil, err
		}
		reg.defs[d.Name] = d
	}
	return reg, nil
}

func (r *Registry) Get(name string) (FeatureDefinition, bool) {
	d, ok := r.defs[name]
	return d, ok
}

func (r *Registry) Groups() []Group {
	out := make([]Group, 0, len(r.groups))
	for _, g := range r.groups {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) Definitions() []FeatureDefinition {
	out := make([]FeatureDefinition, 0, len(r.defs))
	for _, d := range r.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Edition represents a SaaS plan (e.g. "free", "pro", "enterprise") with its
// feature value overrides.
type Edition struct {
	ID          string            `json:"id"`
	Code        string            `json:"code"`
	DisplayName string            `json:"display_name"`
	Description string            `json:"description,omitempty"`
	Features    map[string]string `json:"features"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// EditionStore persists SaaS editions, tenant-edition assignments, and
// per-tenant feature overrides.
type EditionStore interface {
	UpsertEdition(ctx context.Context, ed Edition) error
	GetEdition(ctx context.Context, id string) (Edition, bool, error)
	ListEditions(ctx context.Context) ([]Edition, error)
	DeleteEdition(ctx context.Context, id string) error
	AssignTenantEdition(ctx context.Context, tenantID, editionID string) error
	GetTenantEdition(ctx context.Context, tenantID string) (string, bool, error)
	SetTenantOverride(ctx context.Context, tenantID, featureName, value string) error
	DeleteTenantOverride(ctx context.Context, tenantID, featureName string) error
	ListTenantOverrides(ctx context.Context, tenantID string) (map[string]string, error)
}

// EditionCursor identifies the last edition returned in (code ASC, id ASC) order.
type EditionCursor struct {
	Code string `json:"c"`
	ID   string `json:"i"`
}

// EditionPageQuery specifies a bounded database-level page query for editions.
type EditionPageQuery struct {
	Limit  int
	Offset int
	After  *EditionCursor
}

// PagedEditionStore is optionally implemented by EditionStore backends that
// paginate editions directly in SQL with batch-loaded feature overrides.
type PagedEditionStore interface {
	ListEditionsPage(ctx context.Context, q EditionPageQuery) ([]Edition, int64, error)
}

// ListEditionsPage returns a bounded page of editions ordered by (code ASC, id ASC).
// It delegates to PagedEditionStore when implemented and falls back to
// ListEditions + paging.SlicePage for legacy custom stores.
func ListEditionsPage(ctx context.Context, store EditionStore, req paging.PageRequest) (paging.PageResult[Edition], error) {
	if ctx == nil || store == nil {
		return paging.PageResult[Edition]{}, ErrInvalid
	}
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Edition]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().Add("module", "features.editions").Digest()
	var after *EditionCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[EditionCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[Edition]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
			return paging.PageResult[Edition]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		after = &cur
	}
	encode := func(last Edition) (string, error) {
		return paging.EncodeCursor(EditionCursor{Code: last.Code, ID: last.ID}, binding, nil)
	}
	if ps, ok := store.(PagedEditionStore); ok {
		fetched, total, err := ps.ListEditionsPage(ctx, EditionPageQuery{
			Limit:  norm.FetchLimit(),
			Offset: norm.Offset,
			After:  after,
		})
		if err != nil {
			return paging.PageResult[Edition]{}, err
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := store.ListEditions(ctx)
	if err != nil {
		return paging.PageResult[Edition]{}, err
	}
	var afterFn func(Edition) bool
	if after != nil {
		afterFn = func(ed Edition) bool {
			return ed.Code > after.Code || (ed.Code == after.Code && ed.ID > after.ID)
		}
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

// ResolvedFeature captures the winning value and layer ("default", "edition", "tenant").
type ResolvedFeature struct {
	Name      string    `json:"name"`
	Kind      ValueKind `json:"kind"`
	Value     string    `json:"value"`
	Source    string    `json:"source"`
	EditionID string    `json:"edition_id,omitempty"`
}

// PlanEvaluator resolves features across Default < Edition < Tenant layers
// while enforcing optional security permissions before evaluating feature state.
type PlanEvaluator struct {
	registry   *Registry
	store      EditionStore
	authorizer policy.Authorizer
}

// NewPlanEvaluator creates a PlanEvaluator. authorizer is required when any
// FeatureDefinition declares a Permission. Optional PlanEvaluatorOptions (such
// as WithPlanCache) customize caching without breaking existing call sites.
func NewPlanEvaluator(reg *Registry, store EditionStore, authorizer policy.Authorizer, opts ...PlanEvaluatorOption) (*PlanEvaluator, error) {
	if reg == nil || store == nil {
		return nil, ErrInvalid
	}
	e := &PlanEvaluator{registry: reg, store: store, authorizer: authorizer}
	for _, opt := range opts {
		if opt == nil {
			return nil, ErrInvalid
		}
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Registry returns the underlying feature Registry.
func (e *PlanEvaluator) Registry() *Registry { return e.registry }

// Resolve resolves featureName for the tenant bound in ctx via Default < Edition < Tenant.
func (e *PlanEvaluator) Resolve(ctx context.Context, featureName string) (ResolvedFeature, error) {
	if ctx == nil {
		return ResolvedFeature{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return ResolvedFeature{}, scope.ErrDenied
	}
	return e.resolve(ctx, b.Ref.TenantID, featureName, true)
}

// ResolveForTenant resolves featureName for an explicit tenantID (for internal
// platform checks such as background jobs or quota gates that already authorized).
func (e *PlanEvaluator) ResolveForTenant(ctx context.Context, tenantID, featureName string) (ResolvedFeature, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return ResolvedFeature{}, ErrInvalid
	}
	return e.resolve(ctx, strings.TrimSpace(tenantID), featureName, false)
}

func (e *PlanEvaluator) resolve(ctx context.Context, tenantID, featureName string, checkPerm bool) (ResolvedFeature, error) {
	def, ok := e.registry.Get(featureName)
	if !ok {
		return ResolvedFeature{}, ErrInvalid
	}
	if checkPerm && def.Permission != "" {
		if e.authorizer == nil {
			return ResolvedFeature{}, scope.ErrDenied
		}
		if err := policy.Require(ctx, e.authorizer, def.Permission, nil); err != nil {
			return ResolvedFeature{}, err
		}
	}

	res := ResolvedFeature{
		Name:   def.Name,
		Kind:   def.Kind,
		Value:  def.DefaultValue,
		Source: "default",
	}

	// Layer 2: Edition
	if edID, hasEd, err := e.store.GetTenantEdition(ctx, tenantID); err != nil {
		return ResolvedFeature{}, err
	} else if hasEd && edID != "" {
		ed, found, err := e.store.GetEdition(ctx, edID)
		if err != nil {
			return ResolvedFeature{}, err
		}
		if found {
			res.EditionID = ed.ID
			if v, exists := ed.Features[featureName]; exists {
				if err := def.ValidateValue(v); err != nil {
					return ResolvedFeature{}, err
				}
				res.Value = v
				res.Source = "edition"
			}
		}
	}

	// Layer 3: Tenant override (highest precedence)
	overrides, err := e.store.ListTenantOverrides(ctx, tenantID)
	if err != nil {
		return ResolvedFeature{}, err
	}
	if v, exists := overrides[featureName]; exists {
		if err := def.ValidateValue(v); err != nil {
			return ResolvedFeature{}, err
		}
		res.Value = v
		res.Source = "tenant"
	}
	return res, nil
}

// IsEnabled evaluates a Toggle feature for the current tenant.
func (e *PlanEvaluator) IsEnabled(ctx context.Context, featureName string) (bool, error) {
	res, err := e.Resolve(ctx, featureName)
	if err != nil {
		return false, err
	}
	if res.Kind != Toggle {
		return false, ErrInvalid
	}
	return res.Value == "true", nil
}

// GetNumeric evaluates a Numeric feature for the current tenant.
func (e *PlanEvaluator) GetNumeric(ctx context.Context, featureName string) (int64, error) {
	res, err := e.Resolve(ctx, featureName)
	if err != nil {
		return 0, err
	}
	if res.Kind != Numeric {
		return 0, ErrInvalid
	}
	return strconv.ParseInt(res.Value, 10, 64)
}

// GetNumericForTenant evaluates a Numeric feature for an explicit tenantID.
func (e *PlanEvaluator) GetNumericForTenant(ctx context.Context, tenantID, featureName string) (int64, error) {
	res, err := e.ResolveForTenant(ctx, tenantID, featureName)
	if err != nil {
		return 0, err
	}
	if res.Kind != Numeric {
		return 0, ErrInvalid
	}
	return strconv.ParseInt(res.Value, 10, 64)
}

// GetSelection evaluates a Selection feature for the current tenant.
func (e *PlanEvaluator) GetSelection(ctx context.Context, featureName string) (string, error) {
	res, err := e.Resolve(ctx, featureName)
	if err != nil {
		return "", err
	}
	if res.Kind != Selection {
		return "", ErrInvalid
	}
	return res.Value, nil
}

// RequireFeature enforces that a Toggle feature is enabled for the current tenant.
func (e *PlanEvaluator) RequireFeature(ctx context.Context, featureName string) error {
	enabled, err := e.IsEnabled(ctx, featureName)
	if err != nil {
		return err
	}
	if !enabled {
		return fmt.Errorf("%w: %s", ErrFeatureDisabled, featureName)
	}
	return nil
}

// RequireQuota enforces that projectedUsage does not exceed the tenant's Numeric
// feature limit (negative limits represent unlimited quota).
func (e *PlanEvaluator) RequireQuota(ctx context.Context, featureName string, projectedUsage int64) error {
	if projectedUsage < 0 {
		return fmt.Errorf("%w: projected usage must be non-negative", ErrInvalid)
	}
	limit, err := e.GetNumeric(ctx, featureName)
	if err != nil {
		return err
	}
	if limit >= 0 && projectedUsage > limit {
		return fmt.Errorf("%w: %s (%d > %d)", ErrQuotaExceeded, featureName, projectedUsage, limit)
	}
	return nil
}

// RequireFeatureMiddleware gates an HTTP handler behind a Toggle feature check.
func RequireFeatureMiddleware(eval *PlanEvaluator, featureName string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if eval == nil {
				writeFeatureProblem(w, http.StatusForbidden, "FEATURE_DISABLED", "Feature evaluator unavailable.")
				return
			}
			if err := eval.RequireFeature(r.Context(), featureName); err != nil {
				status := http.StatusForbidden
				code := "FEATURE_DISABLED"
				if errors.Is(err, scope.ErrDenied) {
					code = "ACCESS_DENIED"
				}
				writeFeatureProblem(w, status, code, "Required feature is not enabled for this tenant.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeFeatureProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(status),
		"status": status,
		"code":   code,
		"detail": detail,
	})
}

// MemoryEditionStore is an in-memory EditionStore for tests and single-node prototypes.
type MemoryEditionStore struct {
	mu              sync.RWMutex
	Clock           clock.Clock
	editions        map[string]Edition
	tenantEditions  map[string]string
	tenantOverrides map[string]map[string]string
}

func NewMemoryEditionStore() *MemoryEditionStore {
	return &MemoryEditionStore{
		editions:        make(map[string]Edition),
		tenantEditions:  make(map[string]string),
		tenantOverrides: make(map[string]map[string]string),
	}
}

func (m *MemoryEditionStore) UpsertEdition(_ context.Context, ed Edition) error {
	ed.ID = strings.TrimSpace(ed.ID)
	ed.Code = strings.TrimSpace(ed.Code)
	if ed.ID == "" || ed.Code == "" {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for existingID, existing := range m.editions {
		if existingID != ed.ID && existing.Code == ed.Code {
			return fmt.Errorf("%w: duplicate edition code", ErrInvalid)
		}
	}
	copied := ed
	copied.Features = make(map[string]string, len(ed.Features))
	for k, v := range ed.Features {
		copied.Features[k] = v
	}
	if copied.UpdatedAt.IsZero() {
		copied.UpdatedAt = clock.Effective(m.Clock).Now().UTC()
	}
	m.editions[ed.ID] = copied
	return nil
}

func (m *MemoryEditionStore) GetEdition(_ context.Context, id string) (Edition, bool, error) {
	id = strings.TrimSpace(id)
	m.mu.RLock()
	defer m.mu.RUnlock()
	ed, ok := m.editions[id]
	if !ok {
		return Edition{}, false, nil
	}
	copied := ed
	copied.Features = make(map[string]string, len(ed.Features))
	for k, v := range ed.Features {
		copied.Features[k] = v
	}
	return copied, true, nil
}

func (m *MemoryEditionStore) ListEditions(_ context.Context) ([]Edition, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Edition, 0, len(m.editions))
	for _, ed := range m.editions {
		copied := ed
		copied.Features = make(map[string]string, len(ed.Features))
		for k, v := range ed.Features {
			copied.Features[k] = v
		}
		out = append(out, copied)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

func (m *MemoryEditionStore) ListEditionsPage(ctx context.Context, q EditionPageQuery) ([]Edition, int64, error) {
	if ctx == nil || q.Limit <= 0 || q.Offset < 0 {
		return nil, 0, ErrInvalid
	}
	all, err := m.ListEditions(ctx)
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Code != all[j].Code {
			return all[i].Code < all[j].Code
		}
		return all[i].ID < all[j].ID
	})
	total := int64(len(all))
	var out []Edition
	switch {
	case q.After != nil:
		for _, ed := range all {
			if ed.Code > q.After.Code || (ed.Code == q.After.Code && ed.ID > q.After.ID) {
				out = append(out, ed)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]Edition(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

func (m *MemoryEditionStore) DeleteEdition(_ context.Context, id string) error {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.editions, id)
	for tid, edID := range m.tenantEditions {
		if edID == id {
			delete(m.tenantEditions, tid)
		}
	}
	return nil
}

func (m *MemoryEditionStore) AssignTenantEdition(_ context.Context, tenantID, editionID string) error {
	tenantID = strings.TrimSpace(tenantID)
	editionID = strings.TrimSpace(editionID)
	if tenantID == "" || editionID == "" {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.editions[editionID]; !ok {
		return ErrNotFound
	}
	m.tenantEditions[tenantID] = editionID
	return nil
}

func (m *MemoryEditionStore) GetTenantEdition(_ context.Context, tenantID string) (string, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	edID, ok := m.tenantEditions[tenantID]
	return edID, ok, nil
}

func (m *MemoryEditionStore) SetTenantOverride(_ context.Context, tenantID, featureName, value string) error {
	tenantID = strings.TrimSpace(tenantID)
	featureName = strings.TrimSpace(featureName)
	if tenantID == "" || featureName == "" {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tenantOverrides[tenantID] == nil {
		m.tenantOverrides[tenantID] = make(map[string]string)
	}
	m.tenantOverrides[tenantID][featureName] = value
	return nil
}

func (m *MemoryEditionStore) DeleteTenantOverride(_ context.Context, tenantID, featureName string) error {
	tenantID = strings.TrimSpace(tenantID)
	featureName = strings.TrimSpace(featureName)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tenantOverrides[tenantID], featureName)
	return nil
}

func (m *MemoryEditionStore) ListTenantOverrides(_ context.Context, tenantID string) (map[string]string, error) {
	tenantID = strings.TrimSpace(tenantID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.tenantOverrides[tenantID]
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out, nil
}

var _ EditionStore = (*MemoryEditionStore)(nil)
