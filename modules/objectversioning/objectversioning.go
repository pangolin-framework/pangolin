// Package objectversioning provides FK-free explicit-operation object snapshot
// versioning (Commit/Publish/Restore), canonical JSON hashing & deduplication,
// key-aligned Diff, generic child Reconciler, named Labels, Pins, As-Of queries,
// and retention pruning with mandatory protection rules and external OnPruned hooks.
package objectversioning

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionRead   = "objectversioning.read"
	PermissionManage = "objectversioning.manage"
)

// RegisterPermissions declares objectversioning HTTP permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "objectversioning",
		DisplayName: "Object Versioning",
		Description: "Inspect, commit, publish, restore, label, pin, and diff object versions.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionRead,
		Group:       "objectversioning",
		DisplayName: "Read Object Versions",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "objectversioning",
		Parent:      PermissionRead,
		DisplayName: "Manage Object Versions",
	})
	return nil
}

var (
	ErrInvalid         = verErr{code: "OBJECTVERSIONING_INVALID", status: http.StatusBadRequest}
	ErrNotFound        = verErr{code: "OBJECTVERSIONING_NOT_FOUND", status: http.StatusNotFound}
	ErrVersionConflict = verErr{code: "OBJECTVERSIONING_CONFLICT", status: http.StatusConflict}
)

type verErr struct {
	code   string
	status int
}

func (e verErr) Error() string   { return e.code }
func (e verErr) Code() string    { return e.code }
func (e verErr) HTTPStatus() int { return e.status }

// Version is one immutable snapshot of an object.
type Version struct {
	ID                    string     `json:"id"`
	TenantID              string     `json:"tenant_id"`
	ScopeKind             string     `json:"scope_kind"`
	ScopeID               string     `json:"scope_id"`
	ObjectType            string     `json:"object_type"`
	ObjectID              string     `json:"object_id"`
	Number                int64      `json:"number"`
	Content               string     `json:"content"`
	ContentHash           string     `json:"content_hash"`
	EffectiveFrom         *time.Time `json:"effective_from,omitempty"`
	RestoredFromVersionID string     `json:"restored_from_version_id,omitempty"`
	ActorID               string     `json:"actor_id,omitempty"`
	Note                  string     `json:"note,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

// Label is a named pointer (e.g. "published") to one specific Version.
type Label struct {
	TenantID   string    `json:"tenant_id"`
	ScopeKind  string    `json:"scope_kind"`
	ScopeID    string    `json:"scope_id"`
	ObjectType string    `json:"object_type"`
	ObjectID   string    `json:"object_id"`
	Label      string    `json:"label"`
	VersionID  string    `json:"version_id"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Pin prevents a referenced version from being pruned while held by holder.
type Pin struct {
	TenantID  string    `json:"tenant_id"`
	ScopeKind string    `json:"scope_kind"`
	ScopeID   string    `json:"scope_id"`
	VersionID string    `json:"version_id"`
	Holder    string    `json:"holder"`
	CreatedAt time.Time `json:"created_at"`
}

// CommitRequest creates a snapshot version explicitly.
type CommitRequest struct {
	ObjectType    string
	ObjectID      string
	State         any
	EffectiveFrom *time.Time
	Note          string
	Rules         []CollectionKeyRule
}

// PublishRequest commits a version and assigns a named label (default "published").
type PublishRequest struct {
	ObjectType    string
	ObjectID      string
	State         any
	Label         string // defaults to "published"
	EffectiveFrom *time.Time
	Note          string
	Rules         []CollectionKeyRule
}

// RestoreRequest restores an object to TargetVersionID. When CurrentState is
// supplied and differs from the latest snapshot, a safety snapshot is committed
// first so unsaved draft state is never lost.
type RestoreRequest struct {
	ObjectType      string
	ObjectID        string
	TargetVersionID string
	CurrentState    any // optional safety snapshot before restore
	Note            string
	Rules           []CollectionKeyRule
}

// RetentionKind selects a pruning retention strategy.
type RetentionKind uint8

const (
	RetentionKeepAll RetentionKind = iota
	RetentionKeepLast
	RetentionTiered
)

// RetentionPolicy governs Prune. Protected versions (latest, labeled, pinned,
// or having EffectiveFrom) are ALWAYS exempt regardless of policy.
type RetentionPolicy struct {
	Kind         RetentionKind
	KeepLastN    int
	KeepAllFor   time.Duration
	KeepDailyFor time.Duration
}

func KeepAll() RetentionPolicy       { return RetentionPolicy{Kind: RetentionKeepAll} }
func KeepLast(n int) RetentionPolicy { return RetentionPolicy{Kind: RetentionKeepLast, KeepLastN: n} }
func Tiered(keepAllFor, keepDailyFor time.Duration) RetentionPolicy {
	return RetentionPolicy{Kind: RetentionTiered, KeepAllFor: keepAllFor, KeepDailyFor: keepDailyFor}
}

// OnPrunedHook is called after a version row has been atomically deleted by
// the guarded SQL delete for external artifact cleanup (e.g.
// modules/objectversioning/blob deleting historical physical blobs and
// reclaiming metadata quota).
type OnPrunedHook func(ctx context.Context, v Version) error

// PruneReport summarizes one Prune execution.
type PruneReport struct {
	Evaluated int `json:"evaluated"`
	Protected int `json:"protected"`
	Pruned    int `json:"pruned"`
	Failed    int `json:"failed"`
}

// Store is the persistence contract implemented by modules/objectversioning/database.
type Store interface {
	InsertVersion(ctx context.Context, v Version) error
	GetLatestVersion(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) (Version, bool, error)
	GetVersionByID(ctx context.Context, owner scope.ScopeRef, versionID string) (Version, bool, error)
	ListVersions(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) ([]Version, error)
	GetAsOf(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, at time.Time) (Version, bool, error)
	DeleteVersion(ctx context.Context, owner scope.ScopeRef, versionID string) (bool, error)

	UpsertLabel(ctx context.Context, label Label) error
	GetLabel(ctx context.Context, owner scope.ScopeRef, objectType, objectID, label string) (Label, bool, error)
	ListLabels(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) ([]Label, error)

	InsertPin(ctx context.Context, pin Pin) error
	DeletePin(ctx context.Context, owner scope.ScopeRef, versionID, holder string) error
	ListPinnedVersionIDs(ctx context.Context, owner scope.ScopeRef, versionIDs []string) (map[string]bool, error)
}

// VersionPageQuery specifies a bounded database-level page query ordered by number DESC.
type VersionPageQuery struct {
	Owner       scope.ScopeRef
	ObjectType  string
	ObjectID    string
	Limit       int
	Offset      int
	AfterNumber *int64
}

// PagedStore is optionally implemented by Store backends that paginate object
// versions directly in the database.
type PagedStore interface {
	ListVersionsPage(ctx context.Context, q VersionPageQuery) ([]Version, int64, error)
}

// Service manages explicit object versioning, labels, pins, diff, restore, and pruning.
type Service struct {
	store Store
	clock clock.Clock
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// Option customizes Service.
type Option func(*Service)

// WithClock overrides the UTC clock.
func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

// NewService creates an objectversioning Service.
func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	s := &Service{store: store}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func activeBinding(ctx context.Context) (scope.ScopeBinding, error) {
	if ctx == nil {
		return scope.ScopeBinding{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return b, nil
}

// Commit explicitly creates a new version snapshot after canonicalizing and
// hashing State. If the latest version has an identical ContentHash and no new
// EffectiveFrom is specified, Commit idempotently returns the existing version.
func (s *Service) Commit(ctx context.Context, req CommitRequest) (Version, bool, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return Version{}, false, err
	}
	ot := strings.TrimSpace(req.ObjectType)
	oid := strings.TrimSpace(req.ObjectID)
	if ot == "" || oid == "" || req.State == nil {
		return Version{}, false, ErrInvalid
	}
	content, hash, err := Canonicalize(req.State, req.Rules...)
	if err != nil {
		return Version{}, false, err
	}

	latest, hasLatest, err := s.store.GetLatestVersion(ctx, b.Ref, ot, oid)
	if err != nil {
		return Version{}, false, err
	}
	if hasLatest && latest.ContentHash == hash && req.EffectiveFrom == nil {
		return latest, false, nil
	}

	nextNum := int64(1)
	if hasLatest {
		nextNum = latest.Number + 1
	}
	var eff *time.Time
	if req.EffectiveFrom != nil {
		t := req.EffectiveFrom.UTC()
		eff = &t
	}
	v := Version{
		ID:            "ver_" + rand.Text(),
		TenantID:      b.Ref.TenantID,
		ScopeKind:     b.Ref.Kind,
		ScopeID:       b.Ref.ID,
		ObjectType:    ot,
		ObjectID:      oid,
		Number:        nextNum,
		Content:       content,
		ContentHash:   hash,
		EffectiveFrom: eff,
		ActorID:       b.Principal.ID,
		Note:          strings.TrimSpace(req.Note),
		CreatedAt:     s.now().UTC(),
	}
	if err := s.store.InsertVersion(ctx, v); err != nil {
		return Version{}, false, err
	}
	return v, true, nil
}

// Publish commits State (or reuses identical latest snapshot) and points label
// (default "published") at that version.
func (s *Service) Publish(ctx context.Context, req PublishRequest) (Version, error) {
	labelName := strings.TrimSpace(req.Label)
	if labelName == "" {
		labelName = "published"
	}
	v, _, err := s.Commit(ctx, CommitRequest{
		ObjectType:    req.ObjectType,
		ObjectID:      req.ObjectID,
		State:         req.State,
		EffectiveFrom: req.EffectiveFrom,
		Note:          req.Note,
		Rules:         req.Rules,
	})
	if err != nil {
		return Version{}, err
	}
	if err := s.SetLabel(ctx, v.ObjectType, v.ObjectID, labelName, v.ID); err != nil {
		return Version{}, err
	}
	return v, nil
}

// Restore safely snapshots CurrentState (when provided and changed) before
// creating a new version copying TargetVersionID's content and setting
// RestoredFromVersionID.
func (s *Service) Restore(ctx context.Context, req RestoreRequest) (Version, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return Version{}, err
	}
	ot := strings.TrimSpace(req.ObjectType)
	oid := strings.TrimSpace(req.ObjectID)
	targetID := strings.TrimSpace(req.TargetVersionID)
	if ot == "" || oid == "" || targetID == "" {
		return Version{}, ErrInvalid
	}
	target, found, err := s.store.GetVersionByID(ctx, b.Ref, targetID)
	if err != nil {
		return Version{}, err
	}
	if !found || target.ObjectType != ot || target.ObjectID != oid {
		return Version{}, ErrNotFound
	}

	if req.CurrentState != nil {
		if _, _, err := s.Commit(ctx, CommitRequest{
			ObjectType: ot,
			ObjectID:   oid,
			State:      req.CurrentState,
			Note:       "pre-restore safety snapshot",
			Rules:      req.Rules,
		}); err != nil {
			return Version{}, err
		}
	}

	latest, hasLatest, err := s.store.GetLatestVersion(ctx, b.Ref, ot, oid)
	if err != nil {
		return Version{}, err
	}
	nextNum := int64(1)
	if hasLatest {
		nextNum = latest.Number + 1
	}
	restored := Version{
		ID:                    "ver_" + rand.Text(),
		TenantID:              b.Ref.TenantID,
		ScopeKind:             b.Ref.Kind,
		ScopeID:               b.Ref.ID,
		ObjectType:            ot,
		ObjectID:              oid,
		Number:                nextNum,
		Content:               target.Content,
		ContentHash:           target.ContentHash,
		RestoredFromVersionID: target.ID,
		ActorID:               b.Principal.ID,
		Note:                  strings.TrimSpace(req.Note),
		CreatedAt:             s.now().UTC(),
	}
	if err := s.store.InsertVersion(ctx, restored); err != nil {
		return Version{}, err
	}
	return restored, nil
}

// List returns all versions of (objectType, objectID) ordered by Number DESC.
func (s *Service) List(ctx context.Context, objectType, objectID string) ([]Version, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(objectType) == "" || strings.TrimSpace(objectID) == "" {
		return nil, ErrInvalid
	}
	return s.store.ListVersions(ctx, b.Ref, strings.TrimSpace(objectType), strings.TrimSpace(objectID))
}

type versionCursor struct {
	Number int64 `json:"n"`
}

// ListPage returns a bounded page of versions of (objectType, objectID) ordered
// by Number DESC. Cursors are bound to (owner, objectType, objectID).
func (s *Service) ListPage(ctx context.Context, objectType, objectID string, req paging.PageRequest) (paging.PageResult[Version], error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return paging.PageResult[Version]{}, err
	}
	objType := strings.TrimSpace(objectType)
	objID := strings.TrimSpace(objectID)
	if objType == "" || objID == "" {
		return paging.PageResult[Version]{}, ErrInvalid
	}
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Version]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().
		Add("module", "objectversioning").
		Add("tenant", b.Ref.TenantID).
		Add("scope_kind", b.Ref.Kind).
		Add("scope_id", b.Ref.ID).
		Add("object_type", objType).
		Add("object_id", objID).
		Digest()
	var afterNum *int64
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[versionCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[Version]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if cur.Number <= 0 {
			return paging.PageResult[Version]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		afterNum = &cur.Number
	}
	encode := func(last Version) (string, error) {
		return paging.EncodeCursor(versionCursor{Number: last.Number}, binding, nil)
	}
	if ps, ok := s.store.(PagedStore); ok {
		fetched, total, err := ps.ListVersionsPage(ctx, VersionPageQuery{
			Owner:       b.Ref,
			ObjectType:  objType,
			ObjectID:    objID,
			Limit:       norm.FetchLimit(),
			Offset:      norm.Offset,
			AfterNumber: afterNum,
		})
		if err != nil {
			return paging.PageResult[Version]{}, err
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := s.store.ListVersions(ctx, b.Ref, objType, objID)
	if err != nil {
		return paging.PageResult[Version]{}, err
	}
	var afterFn func(Version) bool
	if afterNum != nil {
		afterFn = func(v Version) bool { return v.Number < *afterNum }
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

// GetByID retrieves one version owned by the active scope.
func (s *Service) GetByID(ctx context.Context, versionID string) (Version, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return Version{}, err
	}
	if strings.TrimSpace(versionID) == "" {
		return Version{}, ErrInvalid
	}
	v, found, err := s.store.GetVersionByID(ctx, b.Ref, strings.TrimSpace(versionID))
	if err != nil {
		return Version{}, err
	}
	if !found {
		return Version{}, ErrNotFound
	}
	return v, nil
}

// DiffVersions computes a key-aligned RFC 6902 diff between two stored versions
// belonging to the same object within the active scope.
func (s *Service) DiffVersions(ctx context.Context, fromVersionID, toVersionID string, rules ...CollectionKeyRule) ([]DiffOp, error) {
	fromV, err := s.GetByID(ctx, fromVersionID)
	if err != nil {
		return nil, err
	}
	toV, err := s.GetByID(ctx, toVersionID)
	if err != nil {
		return nil, err
	}
	if fromV.ObjectType != toV.ObjectType || fromV.ObjectID != toV.ObjectID {
		return nil, ErrNotFound
	}
	return Diff(fromV.Content, toV.Content, rules...)
}

// SetLabel points label at versionID for (objectType, objectID).
func (s *Service) SetLabel(ctx context.Context, objectType, objectID, label, versionID string) error {
	b, err := activeBinding(ctx)
	if err != nil {
		return err
	}
	ot, oid, lbl, vid := strings.TrimSpace(objectType), strings.TrimSpace(objectID), strings.TrimSpace(label), strings.TrimSpace(versionID)
	if ot == "" || oid == "" || lbl == "" || vid == "" {
		return ErrInvalid
	}
	v, found, err := s.store.GetVersionByID(ctx, b.Ref, vid)
	if err != nil {
		return err
	}
	if !found || v.ObjectType != ot || v.ObjectID != oid {
		return ErrNotFound
	}
	return s.store.UpsertLabel(ctx, Label{
		TenantID:   b.Ref.TenantID,
		ScopeKind:  b.Ref.Kind,
		ScopeID:    b.Ref.ID,
		ObjectType: ot,
		ObjectID:   oid,
		Label:      lbl,
		VersionID:  vid,
		UpdatedAt:  s.now().UTC(),
	})
}

// GetByLabel resolves the version currently referenced by label.
func (s *Service) GetByLabel(ctx context.Context, objectType, objectID, label string) (Version, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return Version{}, err
	}
	lbl, found, err := s.store.GetLabel(ctx, b.Ref, strings.TrimSpace(objectType), strings.TrimSpace(objectID), strings.TrimSpace(label))
	if err != nil {
		return Version{}, err
	}
	if !found {
		return Version{}, ErrNotFound
	}
	return s.GetByID(ctx, lbl.VersionID)
}

// Pin protects versionID from pruning on behalf of holder (one row per holder).
func (s *Service) Pin(ctx context.Context, versionID, holder string) error {
	b, err := activeBinding(ctx)
	if err != nil {
		return err
	}
	vid, h := strings.TrimSpace(versionID), strings.TrimSpace(holder)
	if vid == "" || h == "" {
		return ErrInvalid
	}
	if _, found, err := s.store.GetVersionByID(ctx, b.Ref, vid); err != nil {
		return err
	} else if !found {
		return ErrNotFound
	}
	return s.store.InsertPin(ctx, Pin{
		TenantID:  b.Ref.TenantID,
		ScopeKind: b.Ref.Kind,
		ScopeID:   b.Ref.ID,
		VersionID: vid,
		Holder:    h,
		CreatedAt: s.now().UTC(),
	})
}

// Unpin releases holder's pin on versionID.
func (s *Service) Unpin(ctx context.Context, versionID, holder string) error {
	b, err := activeBinding(ctx)
	if err != nil {
		return err
	}
	vid, h := strings.TrimSpace(versionID), strings.TrimSpace(holder)
	if vid == "" || h == "" {
		return ErrInvalid
	}
	return s.store.DeletePin(ctx, b.Ref, vid, h)
}

// GetAsOf returns the latest version whose EffectiveFrom <= at.
func (s *Service) GetAsOf(ctx context.Context, objectType, objectID string, at time.Time) (Version, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return Version{}, err
	}
	if strings.TrimSpace(objectType) == "" || strings.TrimSpace(objectID) == "" || at.IsZero() {
		return Version{}, ErrInvalid
	}
	v, found, err := s.store.GetAsOf(ctx, b.Ref, strings.TrimSpace(objectType), strings.TrimSpace(objectID), at.UTC())
	if err != nil {
		return Version{}, err
	}
	if !found {
		return Version{}, ErrNotFound
	}
	return v, nil
}

func validateRetentionPolicy(p RetentionPolicy) error {
	switch p.Kind {
	case RetentionKeepAll:
		return nil
	case RetentionKeepLast:
		if p.KeepLastN < 0 {
			return ErrInvalid
		}
		return nil
	case RetentionTiered:
		if p.KeepAllFor < 0 || p.KeepDailyFor < 0 {
			return ErrInvalid
		}
		return nil
	default:
		return ErrInvalid
	}
}

// Prune evaluates versions of (objectType, objectID) under policy while
// ALWAYS protecting: (1) latest version, (2) labeled versions, (3) pinned
// versions, and (4) versions with EffectiveFrom != nil. Guarded SQL deletion
// runs atomically before invoking onPruned so concurrently pinned/labeled/latest
// artifacts are never physically deleted.
func (s *Service) Prune(ctx context.Context, objectType, objectID string, policy RetentionPolicy, onPruned OnPrunedHook) (PruneReport, error) {
	b, err := activeBinding(ctx)
	if err != nil {
		return PruneReport{}, err
	}
	ot, oid := strings.TrimSpace(objectType), strings.TrimSpace(objectID)
	if ot == "" || oid == "" {
		return PruneReport{}, ErrInvalid
	}
	if err := validateRetentionPolicy(policy); err != nil {
		return PruneReport{}, err
	}
	versions, err := s.store.ListVersions(ctx, b.Ref, ot, oid)
	if err != nil {
		return PruneReport{}, err
	}
	rep := PruneReport{Evaluated: len(versions)}
	if len(versions) == 0 || policy.Kind == RetentionKeepAll {
		rep.Protected = len(versions)
		return rep, nil
	}

	// Ensure deterministic newest-first order by Number DESC.
	sort.Slice(versions, func(i, j int) bool { return versions[i].Number > versions[j].Number })

	labels, err := s.store.ListLabels(ctx, b.Ref, ot, oid)
	if err != nil {
		return rep, err
	}
	labeled := make(map[string]bool, len(labels))
	for _, l := range labels {
		labeled[l.VersionID] = true
	}

	allIDs := make([]string, len(versions))
	for i, v := range versions {
		allIDs[i] = v.ID
	}
	pinned, err := s.store.ListPinnedVersionIDs(ctx, b.Ref, allIDs)
	if err != nil {
		return rep, err
	}

	now := s.now().UTC()
	keptDay := map[string]bool{}

	for idx, v := range versions {
		// Mandatory exemptions: latest (idx==0), labeled, pinned, or EffectiveFrom set.
		if idx == 0 || labeled[v.ID] || pinned[v.ID] || v.EffectiveFrom != nil {
			rep.Protected++
			continue
		}
		keep := false
		switch policy.Kind {
		case RetentionKeepLast:
			if idx < policy.KeepLastN {
				keep = true
			}
		case RetentionTiered:
			age := now.Sub(v.CreatedAt)
			if age <= policy.KeepAllFor {
				keep = true
			} else if age-policy.KeepAllFor <= policy.KeepDailyFor {
				dayKey := v.CreatedAt.UTC().Format("2006-01-02")
				if !keptDay[dayKey] {
					keptDay[dayKey] = true
					keep = true
				}
			}
		}
		if keep {
			rep.Protected++
			continue
		}
		deleted, err := s.store.DeleteVersion(ctx, b.Ref, v.ID)
		if err != nil {
			rep.Failed++
			continue
		}
		if !deleted {
			rep.Protected++
			continue
		}
		if onPruned != nil {
			if err := onPruned(ctx, v); err != nil {
				rep.Failed++
				continue
			}
		}
		rep.Pruned++
	}
	return rep, nil
}
