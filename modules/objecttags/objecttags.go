// Package objecttags implements decoupled, FK-free polymorphic object tagging
// with forward SQL predicate builders (AnyOf/AllOf/NoneOf), batch N+1-free tag
// loading, cross-type reverse search respecting VisibleFilter ∩ ReadSource,
// delete impact reporting, and orphan link purging.
package objecttags

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionView   = "objecttags.view"
	PermissionManage = "objecttags.manage"
)

// RegisterPermissions declares objecttags HTTP permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "objecttags",
		DisplayName: "Object Tags",
		Description: "View, manage, and search polymorphic object tags.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionView,
		Group:       "objecttags",
		DisplayName: "View Object Tags",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "objecttags",
		Parent:      PermissionView,
		DisplayName: "Manage Object Tags",
	})
	return nil
}

var (
	ErrInvalid      = tagErr{code: "OBJECTTAGS_INVALID", status: http.StatusBadRequest}
	ErrNotFound     = tagErr{code: "OBJECTTAGS_NOT_FOUND", status: http.StatusNotFound}
	ErrConflict     = tagErr{code: "OBJECTTAGS_CONFLICT", status: http.StatusConflict}
	ErrUnregistered = tagErr{code: "OBJECTTAGS_UNREGISTERED_TYPE", status: http.StatusBadRequest}
)

type tagErr struct {
	code   string
	status int
}

func (e tagErr) Error() string   { return e.code }
func (e tagErr) Code() string    { return e.code }
func (e tagErr) HTTPStatus() int { return e.status }

// NormalizeName normalizes tag display names for uniqueness within an owner scope.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Tag is one scope-owned tag catalog entry.
type Tag struct {
	ID             string          `json:"id"`
	TenantID       string          `json:"tenant_id"`
	ScopeKind      string          `json:"scope_kind"`
	ScopeID        string          `json:"scope_id"`
	Name           string          `json:"name"`
	NormalizedName string          `json:"normalized_name"`
	Extra          json.RawMessage `json:"extra,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// MatchMode controls multi-tag forward and reverse filtering semantics.
type MatchMode string

const (
	MatchAnyOf  MatchMode = "any_of"
	MatchAllOf  MatchMode = "all_of"
	MatchNoneOf MatchMode = "none_of"
)

// ReadSource distinguishes internal scope access from cross-boundary shared access.
type ReadSource uint8

const (
	DataAccessScope ReadSource = 1 << iota
	CrossBoundaryAccessScope
)

// ReadSourceResolver resolves which ReadSource bitmask applies for an object
// type on the current request. Without the sharelink bridge loaded, the
// default resolver always returns DataAccessScope.
type ReadSourceResolver interface {
	ResolveReadSource(ctx context.Context, objectType string) (ReadSource, error)
}

type defaultReadSourceResolver struct{}

func (defaultReadSourceResolver) ResolveReadSource(context.Context, string) (ReadSource, error) {
	return DataAccessScope, nil
}

// VisibilityRequest carries candidate object IDs for a registered type so the
// application's VisibleFilter can enforce resource visibility independently of
// tag permissions.
type VisibilityRequest struct {
	Owner        scope.ScopeRef
	ObjectType   string
	CandidateIDs []string
	ReadSource   ReadSource
}

// TaggableSpec registers an application object type without touching domain structs.
type TaggableSpec struct {
	Type          string
	DisplayName   string
	VisibleFilter func(ctx context.Context, req VisibilityRequest) ([]string, error)
	ResolveTitles func(ctx context.Context, ids []string) (map[string]string, error)
	ExistsFilter  func(ctx context.Context, ids []string) (map[string]bool, error)
}

// ImpactItem reports how many objects of one type reference a tag.
type ImpactItem struct {
	ObjectType string `json:"object_type"`
	Count      int64  `json:"count"`
}

// ImpactReport summarizes objects affected before deleting a tag.
type ImpactReport struct {
	TagID  string       `json:"tag_id"`
	Total  int64        `json:"total"`
	ByType []ImpactItem `json:"by_type"`
}

// SearchRequest configures cross-type reverse search by tags.
type SearchRequest struct {
	TagIDs      []string  `json:"tag_ids"`
	Mode        MatchMode `json:"mode,omitempty"` // any_of (default) or all_of
	ObjectTypes []string  `json:"object_types,omitempty"`
	Limit       int       `json:"limit,omitempty"`
	Offset      int       `json:"offset,omitempty"`
}

// SearchHit is one lightweight reverse-search result (only type, id, title).
type SearchHit struct {
	ObjectType string `json:"object_type"`
	ObjectID   string `json:"object_id"`
	Title      string `json:"title,omitempty"`
}

// SearchPage is a paginated reverse-search result.
type SearchPage struct {
	Items []SearchHit `json:"items"`
	Total int         `json:"total"`
}

// PurgeReport summarizes one PurgeOrphans cleanup pass.
type PurgeReport struct {
	Scanned int `json:"scanned"`
	Purged  int `json:"purged"`
}

// Store is the persistence contract implemented by modules/objecttags/database.
type Store interface {
	CreateTag(ctx context.Context, tag Tag) error
	UpdateTag(ctx context.Context, tag Tag) error
	GetTag(ctx context.Context, owner scope.ScopeRef, id string) (Tag, bool, error)
	ListTags(ctx context.Context, owner scope.ScopeRef, query string) ([]Tag, error)
	DeleteTagCascade(ctx context.Context, owner scope.ScopeRef, id string) error

	AssignLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string, at time.Time) error
	UnassignLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string) error
	ReplaceLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string, at time.Time) error

	BatchTagsForObjects(ctx context.Context, owner scope.ScopeRef, objectType string, objectIDs []string) (map[string][]Tag, error)
	FindObjectsByTags(ctx context.Context, owner scope.ScopeRef, objectType string, tagIDs []string, mode MatchMode) ([]string, error)
	TagImpact(ctx context.Context, owner scope.ScopeRef, tagID string) ([]ImpactItem, error)
	ListLinkedObjectIDs(ctx context.Context, owner scope.ScopeRef, objectType string) ([]string, error)
	DeleteLinksForObjects(ctx context.Context, owner scope.ScopeRef, objectType string, objectIDs []string) (int, error)
}

// PredicateSQL builds a dialect-neutral SQL WHERE predicate (compatible with
// database.WhereBuilder and persistence/bob) for filtering business entities
// by tag membership without N+1 queries.
// objectIDExpr is a trusted SQL column expression such as `"books"."id"`.
func PredicateSQL(dialect dbport.Dialect, mode MatchMode, objectType, objectIDExpr string, owner scope.ScopeRef, tagIDs []string, startParam int) (string, []any, error) {
	if strings.TrimSpace(objectType) == "" || strings.TrimSpace(objectIDExpr) == "" || scope.Validate(owner) != nil || len(tagIDs) == 0 {
		return "", nil, ErrInvalid
	}
	if startParam <= 0 {
		startParam = 1
	}
	d := dialect.Effective()
	linksTable := d.Table("pangolin_objecttags", "links")

	cleanIDs := make([]string, 0, len(tagIDs))
	for _, id := range tagIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return "", nil, ErrInvalid
		}
		if !slices.Contains(cleanIDs, id) {
			cleanIDs = append(cleanIDs, id)
		}
	}

	args := []any{owner.TenantID, owner.Kind, owner.ID, strings.TrimSpace(objectType)}
	p1 := d.Placeholder(startParam)
	p2 := d.Placeholder(startParam + 1)
	p3 := d.Placeholder(startParam + 2)
	p4 := d.Placeholder(startParam + 3)
	inPH := d.Placeholders(startParam+4, len(cleanIDs))
	for _, id := range cleanIDs {
		args = append(args, id)
	}

	baseCond := fmt.Sprintf(
		"_pg_ot_l.tenant_id = %s AND _pg_ot_l.scope_kind = %s AND _pg_ot_l.scope_id = %s AND _pg_ot_l.object_type = %s AND _pg_ot_l.object_id = %s AND _pg_ot_l.tag_id IN (%s)",
		p1, p2, p3, p4, objectIDExpr, inPH,
	)

	switch mode {
	case MatchAnyOf, "":
		return fmt.Sprintf("EXISTS (SELECT 1 FROM %s _pg_ot_l WHERE %s)", linksTable, baseCond), args, nil
	case MatchNoneOf:
		return fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s _pg_ot_l WHERE %s)", linksTable, baseCond), args, nil
	case MatchAllOf:
		countPH := d.Placeholder(startParam + 4 + len(cleanIDs))
		args = append(args, len(cleanIDs))
		return fmt.Sprintf("(SELECT COUNT(DISTINCT _pg_ot_l.tag_id) FROM %s _pg_ot_l WHERE %s) = %s", linksTable, baseCond, countPH), args, nil
	default:
		return "", nil, fmt.Errorf("%w: unsupported match mode %q", ErrInvalid, mode)
	}
}

// Service orchestrates tag management, polymorphic assignment, N+1-free batch
// reads, cross-type visibility-filtered search, and orphan cleanup.
type Service struct {
	store      Store
	readSource ReadSourceResolver
	clock      clock.Clock

	mu        sync.RWMutex
	taggables map[string]TaggableSpec
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// Option customizes Service.
type Option func(*Service)

// WithReadSourceResolver replaces the default DataAccessScope-only resolver
// (used by modules/objecttags/sharelink to enable CrossBoundaryAccessScope).
func WithReadSourceResolver(r ReadSourceResolver) Option {
	return func(s *Service) {
		if r != nil {
			s.readSource = r
		}
	}
}

// WithClock overrides the UTC clock.
func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

// NewService constructs an objecttags Service.
func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	s := &Service{
		store:      store,
		readSource: defaultReadSourceResolver{},
		taggables:  make(map[string]TaggableSpec),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

// RegisterTaggable declares one taggable business object type.
func (s *Service) RegisterTaggable(spec TaggableSpec) error {
	if s == nil {
		return ErrInvalid
	}
	spec.Type = strings.TrimSpace(spec.Type)
	if spec.Type == "" || spec.VisibleFilter == nil {
		return fmt.Errorf("%w: taggable type and VisibleFilter are required", ErrInvalid)
	}
	if spec.DisplayName == "" {
		spec.DisplayName = spec.Type
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.taggables[spec.Type]; dup {
		return fmt.Errorf("%w: duplicate taggable type %q", ErrConflict, spec.Type)
	}
	s.taggables[spec.Type] = spec
	return nil
}

func (s *Service) requireTaggable(objectType string) (TaggableSpec, error) {
	s.mu.RLock()
	spec, ok := s.taggables[strings.TrimSpace(objectType)]
	s.mu.RUnlock()
	if !ok {
		return TaggableSpec{}, fmt.Errorf("%w: %s", ErrUnregistered, objectType)
	}
	return spec, nil
}

func activeOwner(ctx context.Context) (scope.ScopeRef, error) {
	if ctx == nil {
		return scope.ScopeRef{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ScopeRef{}, scope.ErrDenied
	}
	return b.Ref, nil
}

// CreateTag creates a new tag owned by the active scope.
func (s *Service) CreateTag(ctx context.Context, name string, extra json.RawMessage) (Tag, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return Tag{}, err
	}
	name = strings.TrimSpace(name)
	norm := NormalizeName(name)
	if norm == "" || len(name) > 191 {
		return Tag{}, ErrInvalid
	}
	if len(extra) == 0 {
		extra = json.RawMessage(`{}`)
	} else if !json.Valid(extra) {
		return Tag{}, ErrInvalid
	}
	now := s.now().UTC()
	tag := Tag{
		ID:             "tag_" + rand.Text(),
		TenantID:       owner.TenantID,
		ScopeKind:      owner.Kind,
		ScopeID:        owner.ID,
		Name:           name,
		NormalizedName: norm,
		Extra:          extra,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.CreateTag(ctx, tag); err != nil {
		return Tag{}, err
	}
	return tag, nil
}

// UpdateTag updates a tag's display name and/or extra metadata.
func (s *Service) UpdateTag(ctx context.Context, id, name string, extra json.RawMessage) (Tag, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return Tag{}, err
	}
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	norm := NormalizeName(name)
	if id == "" || norm == "" || len(name) > 191 {
		return Tag{}, ErrInvalid
	}
	existing, found, err := s.store.GetTag(ctx, owner, id)
	if err != nil {
		return Tag{}, err
	}
	if !found {
		return Tag{}, ErrNotFound
	}
	if len(extra) > 0 {
		if !json.Valid(extra) {
			return Tag{}, ErrInvalid
		}
		existing.Extra = extra
	}
	existing.Name = name
	existing.NormalizedName = norm
	existing.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateTag(ctx, existing); err != nil {
		return Tag{}, err
	}
	return existing, nil
}

// ListTags lists tags owned by the active scope, optionally matching query.
func (s *Service) ListTags(ctx context.Context, query string) ([]Tag, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListTags(ctx, owner, strings.TrimSpace(query))
}

// Impact returns per-type counts of objects currently referencing tagID.
func (s *Service) Impact(ctx context.Context, tagID string) (ImpactReport, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return ImpactReport{}, err
	}
	tagID = strings.TrimSpace(tagID)
	if tagID == "" {
		return ImpactReport{}, ErrInvalid
	}
	if _, found, err := s.store.GetTag(ctx, owner, tagID); err != nil {
		return ImpactReport{}, err
	} else if !found {
		return ImpactReport{}, ErrNotFound
	}
	items, err := s.store.TagImpact(ctx, owner, tagID)
	if err != nil {
		return ImpactReport{}, err
	}
	var total int64
	for _, it := range items {
		total += it.Count
	}
	return ImpactReport{TagID: tagID, Total: total, ByType: items}, nil
}

// DeleteTag removes tagID and cascades removal of all its polymorphic links
// within the same transaction.
func (s *Service) DeleteTag(ctx context.Context, tagID string) error {
	owner, err := activeOwner(ctx)
	if err != nil {
		return err
	}
	tagID = strings.TrimSpace(tagID)
	if tagID == "" {
		return ErrInvalid
	}
	return s.store.DeleteTagCascade(ctx, owner, tagID)
}

func cleanIDList(ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, ErrInvalid
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// AssignTags attaches tagIDs to (objectType, objectID) after verifying the
// object is visible under DataAccessScope (TaggableSpec.VisibleFilter).
func (s *Service) AssignTags(ctx context.Context, objectType, objectID string, tagIDs []string) error {
	owner, err := activeOwner(ctx)
	if err != nil {
		return err
	}
	spec, err := s.requireTaggable(objectType)
	if err != nil {
		return err
	}
	objectID = strings.TrimSpace(objectID)
	clean, err := cleanIDList(tagIDs)
	if objectID == "" || err != nil || len(clean) == 0 {
		return ErrInvalid
	}
	if err := s.checkVisibleSpec(ctx, owner, spec, objectID, false); err != nil {
		return err
	}
	for _, tid := range clean {
		if _, found, err := s.store.GetTag(ctx, owner, tid); err != nil {
			return err
		} else if !found {
			return ErrNotFound
		}
	}
	return s.store.AssignLinks(ctx, owner, spec.Type, objectID, clean, s.now().UTC())
}

// UnassignTags detaches tagIDs from (objectType, objectID) after verifying the
// object is visible under DataAccessScope (TaggableSpec.VisibleFilter).
func (s *Service) UnassignTags(ctx context.Context, objectType, objectID string, tagIDs []string) error {
	owner, err := activeOwner(ctx)
	if err != nil {
		return err
	}
	spec, err := s.requireTaggable(objectType)
	if err != nil {
		return err
	}
	objectID = strings.TrimSpace(objectID)
	clean, err := cleanIDList(tagIDs)
	if objectID == "" || err != nil || len(clean) == 0 {
		return ErrInvalid
	}
	if err := s.checkVisibleSpec(ctx, owner, spec, objectID, false); err != nil {
		return err
	}
	return s.store.UnassignLinks(ctx, owner, spec.Type, objectID, clean)
}

// ReplaceTags replaces the full tag set assigned to (objectType, objectID)
// after verifying the object is visible under DataAccessScope (TaggableSpec.VisibleFilter).
func (s *Service) ReplaceTags(ctx context.Context, objectType, objectID string, tagIDs []string) error {
	owner, err := activeOwner(ctx)
	if err != nil {
		return err
	}
	spec, err := s.requireTaggable(objectType)
	if err != nil {
		return err
	}
	objectID = strings.TrimSpace(objectID)
	clean, err := cleanIDList(tagIDs)
	if objectID == "" || err != nil {
		return ErrInvalid
	}
	if err := s.checkVisibleSpec(ctx, owner, spec, objectID, false); err != nil {
		return err
	}
	for _, tid := range clean {
		if _, found, err := s.store.GetTag(ctx, owner, tid); err != nil {
			return err
		} else if !found {
			return ErrNotFound
		}
	}
	return s.store.ReplaceLinks(ctx, owner, spec.Type, objectID, clean, s.now().UTC())
}

func (s *Service) checkVisibleSpec(ctx context.Context, owner scope.ScopeRef, spec TaggableSpec, oid string, allowCrossBoundary bool) error {
	rs := DataAccessScope
	if allowCrossBoundary {
		var err error
		rs, err = s.readSource.ResolveReadSource(ctx, spec.Type)
		if err != nil {
			return err
		}
	}
	visible, err := spec.VisibleFilter(ctx, VisibilityRequest{
		Owner:        owner,
		ObjectType:   spec.Type,
		CandidateIDs: []string{oid},
		ReadSource:   rs,
	})
	if err != nil {
		return err
	}
	if !slices.Contains(visible, oid) {
		return ErrNotFound
	}
	return nil
}

// CheckVisible verifies that objectID of registered objectType is visible to
// the caller according to TaggableSpec.VisibleFilter. When allowCrossBoundary
// is true (read paths), the configured ReadSourceResolver is consulted; write
// paths should pass false so only DataAccessScope visibility is accepted.
// Returns ErrNotFound if the object is not visible.
func (s *Service) CheckVisible(ctx context.Context, objectType, objectID string, allowCrossBoundary bool) error {
	owner, err := activeOwner(ctx)
	if err != nil {
		return err
	}
	spec, err := s.requireTaggable(objectType)
	if err != nil {
		return err
	}
	oid := strings.TrimSpace(objectID)
	if oid == "" {
		return ErrInvalid
	}
	return s.checkVisibleSpec(ctx, owner, spec, oid, allowCrossBoundary)
}

// BatchTagsForObjects loads tags for an entire page of objectIDs in one SQL query.
func (s *Service) BatchTagsForObjects(ctx context.Context, objectType string, objectIDs []string) (map[string][]Tag, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireTaggable(objectType); err != nil {
		return nil, err
	}
	if len(objectIDs) == 0 {
		return map[string][]Tag{}, nil
	}
	clean, err := cleanIDList(objectIDs)
	if err != nil {
		return nil, err
	}
	return s.store.BatchTagsForObjects(ctx, owner, strings.TrimSpace(objectType), clean)
}

// Search performs a cross-type reverse tag search intersecting each registered
// type with its VisibleFilter under the resolved ReadSource.
func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchPage, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return SearchPage{}, err
	}
	tagIDs, err := cleanIDList(req.TagIDs)
	if err != nil || len(tagIDs) == 0 {
		return SearchPage{}, ErrInvalid
	}
	mode := req.Mode
	if mode == "" {
		mode = MatchAnyOf
	}
	if mode != MatchAnyOf && mode != MatchAllOf {
		return SearchPage{}, ErrInvalid
	}

	s.mu.RLock()
	var specs []TaggableSpec
	if len(req.ObjectTypes) == 0 {
		for _, sp := range s.taggables {
			specs = append(specs, sp)
		}
	} else {
		seenTypes := make(map[string]bool, len(req.ObjectTypes))
		for _, ot := range req.ObjectTypes {
			sp, ok := s.taggables[strings.TrimSpace(ot)]
			if !ok {
				s.mu.RUnlock()
				return SearchPage{}, fmt.Errorf("%w: %s", ErrUnregistered, ot)
			}
			if seenTypes[sp.Type] {
				continue
			}
			seenTypes[sp.Type] = true
			specs = append(specs, sp)
		}
	}
	s.mu.RUnlock()
	sort.Slice(specs, func(i, j int) bool { return specs[i].Type < specs[j].Type })

	var allHits []SearchHit
	for _, sp := range specs {
		candidates, err := s.store.FindObjectsByTags(ctx, owner, sp.Type, tagIDs, mode)
		if err != nil {
			return SearchPage{}, err
		}
		if len(candidates) == 0 {
			continue
		}
		rs, err := s.readSource.ResolveReadSource(ctx, sp.Type)
		if err != nil {
			return SearchPage{}, err
		}
		visible, err := sp.VisibleFilter(ctx, VisibilityRequest{
			Owner:        owner,
			ObjectType:   sp.Type,
			CandidateIDs: candidates,
			ReadSource:   rs,
		})
		if err != nil {
			return SearchPage{}, err
		}
		if len(visible) == 0 {
			continue
		}
		sort.Strings(visible)
		for _, id := range visible {
			allHits = append(allHits, SearchHit{ObjectType: sp.Type, ObjectID: id})
		}
	}

	total := len(allHits)
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	pageItems := slices.Clone(allHits[offset:end])

	// Resolve titles ONLY for the returned page slice!
	byType := map[string][]int{}
	for idx, h := range pageItems {
		byType[h.ObjectType] = append(byType[h.ObjectType], idx)
	}
	for ot, idxs := range byType {
		s.mu.RLock()
		sp := s.taggables[ot]
		s.mu.RUnlock()
		if sp.ResolveTitles == nil {
			continue
		}
		ids := make([]string, len(idxs))
		for i, pos := range idxs {
			ids[i] = pageItems[pos].ObjectID
		}
		titles, err := sp.ResolveTitles(ctx, ids)
		if err != nil {
			return SearchPage{}, err
		}
		for _, pos := range idxs {
			pageItems[pos].Title = titles[pageItems[pos].ObjectID]
		}
	}

	return SearchPage{Items: pageItems, Total: total}, nil
}

// PurgeOrphans removes tag links whose target objects no longer exist according
// to each registered type's ExistsFilter.
func (s *Service) PurgeOrphans(ctx context.Context) (PurgeReport, error) {
	owner, err := activeOwner(ctx)
	if err != nil {
		return PurgeReport{}, err
	}
	s.mu.RLock()
	specs := make([]TaggableSpec, 0, len(s.taggables))
	for _, sp := range s.taggables {
		specs = append(specs, sp)
	}
	s.mu.RUnlock()

	var rep PurgeReport
	for _, sp := range specs {
		if sp.ExistsFilter == nil {
			continue
		}
		ids, err := s.store.ListLinkedObjectIDs(ctx, owner, sp.Type)
		if err != nil {
			return rep, err
		}
		if len(ids) == 0 {
			continue
		}
		rep.Scanned += len(ids)
		existsMap, err := sp.ExistsFilter(ctx, ids)
		if err != nil {
			return rep, err
		}
		var orphans []string
		for _, id := range ids {
			if !existsMap[id] {
				orphans = append(orphans, id)
			}
		}
		if len(orphans) > 0 {
			deleted, err := s.store.DeleteLinksForObjects(ctx, owner, sp.Type, orphans)
			if err != nil {
				return rep, err
			}
			rep.Purged += deleted
		}
	}
	return rep, nil
}
