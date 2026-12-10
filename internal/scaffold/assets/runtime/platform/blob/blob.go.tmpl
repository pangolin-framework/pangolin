// Package blob provides typed Blob Containers with per-container provider
// binding, default fallback providers, multi-tenant isolation, two-phase
// Stage/Commit uploads, background orphan GC, usage tracking, and quota checks.
package blob

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid        = errors.New("BLOB_INVALID")
	ErrNotFound       = blobError{code: "BLOB_NOT_FOUND", status: http.StatusNotFound}
	ErrQuotaExceeded  = blobError{code: "BLOB_QUOTA_EXCEEDED", status: http.StatusForbidden}
	ErrObjectTooLarge = blobError{code: "BLOB_TOO_LARGE", status: http.StatusRequestEntityTooLarge}
	ErrStateConflict  = blobError{code: "BLOB_STATE_CONFLICT", status: http.StatusConflict}
)

type blobError struct {
	code   string
	status int
}

func (e blobError) Error() string   { return e.code }
func (e blobError) Code() string    { return e.code }
func (e blobError) HTTPStatus() int { return e.status }

// State represents the two-phase lifecycle state of a stored blob.
type State string

const (
	StateStaged    State = "staged"
	StateCommitted State = "committed"
	StateDeleting  State = "deleting"
)

// Provider is the physical object storage adapter implemented by local
// filesystem, memory, and platform/blob/s3.
type Provider interface {
	Put(ctx context.Context, storageKey string, r io.Reader, size int64, contentType string) error
	Get(ctx context.Context, storageKey string) (io.ReadCloser, error)
	Delete(ctx context.Context, storageKey string) error
	Exists(ctx context.Context, storageKey string) (bool, error)
}

// Object records metadata for one staged, committed, or deleting blob.
type Object struct {
	ID          string
	Container   string
	TenantID    string
	ScopeKind   string
	ScopeID     string
	LogicalName string
	StorageKey  string
	ContentType string
	SizeBytes   int64
	SHA256      string
	State       State
	ExpiresAt   *time.Time
	CreatedAt   time.Time
	CommittedAt *time.Time
}

// UsageSummary reports byte and object totals for a tenant/container.
type UsageSummary struct {
	CommittedBytes int64
	StagedBytes    int64
	ObjectCount    int64
}

// GCReport summarizes one orphan garbage collection sweep.
type GCReport struct {
	Scanned int
	Deleted int
	Failed  int
}

// MetadataStore persists blob lifecycle state and usage statistics.
type MetadataStore interface {
	InsertStaged(ctx context.Context, obj Object) error
	Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (Object, error)
	Get(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, bool, error)
	MarkDeleting(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error)
	DeleteRecord(ctx context.Context, id string) error
	ListOrphans(ctx context.Context, now time.Time, limit int) ([]Object, error)
	Usage(ctx context.Context, container, tenantID string) (UsageSummary, error)
}

// QuotaChecker returns the maximum allowed bytes for a tenant and feature name.
// Returning a negative value means unlimited; returning ErrQuotaExceeded denies.
type QuotaChecker func(ctx context.Context, tenantID, quotaFeature string) (int64, error)

// OverwritePolicy is an optional hook invoked by Container.Overwrite when
// replacing an existing committed blob. When nil (default), Overwrite marks
// the previous object for deletion (in-place replacement). Returning
// preserveOld=true retains the previous physical storage key (for example, so
// modules/objectversioning/blob can archive historical snapshots and reclaim
// them later on prune).
type OverwritePolicy interface {
	BeforeOverwrite(ctx context.Context, existing, replacement Object) (preserveOld bool, err error)
}

// DefaultMaxObjectBytes is the safety cap applied by Container.Stage when
// ContainerConfig.MaxObjectBytes is unset (0), preventing unbounded memory
// buffering on misconfigured upload containers.
const DefaultMaxObjectBytes int64 = 64 << 20

// ContainerConfig declares one named Blob Container.
type ContainerConfig struct {
	Name           string
	Provider       Provider      // Optional; falls back to Registry default provider when nil.
	MultiTenant    *bool         // Defaults to true when nil.
	QuotaFeature   string        // Optional numeric feature name checked via QuotaChecker.
	MaxObjectBytes int64         // Optional per-object size limit (0 = DefaultMaxObjectBytes, 64 MiB).
	StagingTTL     time.Duration // Defaults to 1 hour when <= 0.
}

func (c ContainerConfig) effectiveMaxObjectBytes() int64 {
	if c.MaxObjectBytes > 0 {
		return c.MaxObjectBytes
	}
	return DefaultMaxObjectBytes
}

func (c ContainerConfig) isMultiTenant() bool {
	if c.MultiTenant == nil {
		return true
	}
	return *c.MultiTenant
}

func (c ContainerConfig) effectiveStagingTTL() time.Duration {
	if c.StagingTTL <= 0 {
		return time.Hour
	}
	return c.StagingTTL
}

// BoolPtr returns a pointer to b (convenience helper for ContainerConfig.MultiTenant).
func BoolPtr(b bool) *bool { return &b }

// Registry manages named Blob Containers, a default fallback provider,
// metadata persistence, quota checks, and orphan GC.
type Registry struct {
	defaultProvider Provider
	store           MetadataStore
	quota           QuotaChecker
	overwritePolicy OverwritePolicy
	clock           clock.Clock

	mu         sync.RWMutex
	containers map[string]ContainerConfig
}

func (r *Registry) now() time.Time { return clock.Effective(r.clock).Now().UTC() }

// RegistryOption customizes Registry.
type RegistryOption func(*Registry)

// WithQuotaChecker attaches a tenant plan quota resolver (e.g. features.PlanEvaluator.GetNumericForTenant).
func WithQuotaChecker(fn QuotaChecker) RegistryOption {
	return func(r *Registry) { r.quota = fn }
}

// WithOverwritePolicy attaches an optional OverwritePolicy hook (nil = default in-place overwrite).
func WithOverwritePolicy(p OverwritePolicy) RegistryOption {
	return func(r *Registry) { r.overwritePolicy = p }
}

// WithClock overrides the clock used for staging TTL and GC timestamps.
func WithClock(c clock.Clock) RegistryOption {
	return func(r *Registry) {
		if c != nil {
			r.clock = c
		}
	}
}

// NewRegistry creates a Blob Container Registry with a fallback default provider.
func NewRegistry(defaultProvider Provider, store MetadataStore, opts ...RegistryOption) (*Registry, error) {
	if defaultProvider == nil || store == nil {
		return nil, ErrInvalid
	}
	r := &Registry{
		defaultProvider: defaultProvider,
		store:           store,
		containers:      make(map[string]ContainerConfig),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.clock = clock.Effective(r.clock)
	return r, nil
}

// CommittedTransitionStore is optionally implemented by MetadataStore backends
// to atomically transition a blob from StateCommitted to StateDeleting,
// returning ErrStateConflict if the blob is no longer committed.
type CommittedTransitionStore interface {
	MarkDeletingIfCommitted(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error)
}

// ExpiredStagedClaimStore is optionally implemented by MetadataStore backends
// to atomically transition an expired StateStaged row to StateDeleting before
// CollectOrphans deletes physical bytes, preventing Commit vs GC races.
type ExpiredStagedClaimStore interface {
	ClaimExpiredStaged(ctx context.Context, id string, now time.Time) (bool, error)
}

// QuotaReserveStore is optionally implemented by MetadataStore backends to
// atomically reserve tenant quota bytes (when limitBytes >= 0) and persist a
// StateStaged metadata row in a single serialized transaction, preventing both
// concurrent quota oversubscription and unregistered physical orphan objects.
type QuotaReserveStore interface {
	ReserveAndInsertStaged(ctx context.Context, obj Object, limitBytes int64) error
}

func validContainerName(name string) bool {
	if len(name) == 0 || len(name) > 128 || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 {
			if !isAlphaNum {
				return false
			}
			continue
		}
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func validKeySegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." ||
		strings.Contains(seg, "/") ||
		strings.Contains(seg, "\\") ||
		strings.Contains(seg, "..") ||
		strings.ContainsRune(seg, 0) {
		return false
	}
	return true
}

// Register declares a named container with its own provider or fallback binding.
func (r *Registry) Register(cfg ContainerConfig) error {
	if !validContainerName(cfg.Name) {
		return ErrInvalid
	}
	if cfg.MaxObjectBytes < 0 {
		return ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.containers[cfg.Name]; exists {
		return fmt.Errorf("%w: duplicate container %q", ErrInvalid, cfg.Name)
	}
	r.containers[cfg.Name] = cfg
	return nil
}

// Container returns a handle for containerName. If containerName was not
// explicitly registered, it resolves through the default fallback container
// using defaultProvider and MultiTenant=true.
func (r *Registry) Container(containerName string) (*Container, error) {
	if !validContainerName(containerName) {
		return nil, ErrInvalid
	}
	r.mu.RLock()
	cfg, ok := r.containers[containerName]
	r.mu.RUnlock()
	if !ok {
		cfg = ContainerConfig{
			Name:     containerName,
			Provider: r.defaultProvider,
		}
	}
	prov := cfg.Provider
	if prov == nil {
		prov = r.defaultProvider
	}
	return &Container{
		registry: r,
		cfg:      cfg,
		provider: prov,
	}, nil
}

// TypedContainer provides a compile-time typed handle for a specific Blob Container.
type TypedContainer[Tag any] struct {
	*Container
}

// ContainerFor resolves a compile-time typed handle for containerName.
func ContainerFor[Tag any](r *Registry, containerName string) (*TypedContainer[Tag], error) {
	if r == nil {
		return nil, ErrInvalid
	}
	c, err := r.Container(containerName)
	if err != nil {
		return nil, err
	}
	return &TypedContainer[Tag]{Container: c}, nil
}

// CollectOrphans physically deletes expired staged blobs and deleting blobs
// from their respective providers and removes their metadata records.
func (r *Registry) CollectOrphans(ctx context.Context, limit int) (GCReport, error) {
	if ctx == nil {
		return GCReport{}, ErrInvalid
	}
	if limit <= 0 {
		limit = 100
	}
	now := r.now().UTC()
	orphans, err := r.store.ListOrphans(ctx, now, limit)
	if err != nil {
		return GCReport{}, err
	}
	rep := GCReport{Scanned: len(orphans)}
	claimer, hasClaimer := r.store.(ExpiredStagedClaimStore)
	for _, obj := range orphans {
		c, err := r.Container(obj.Container)
		if err != nil {
			rep.Failed++
			continue
		}
		if obj.State == StateStaged {
			if hasClaimer {
				claimed, err := claimer.ClaimExpiredStaged(ctx, obj.ID, now)
				if err != nil {
					rep.Failed++
					continue
				}
				if !claimed {
					// Concurrent Commit won or another GC worker already claimed it;
					// never delete physical bytes.
					continue
				}
			} else {
				if _, err := r.store.MarkDeleting(ctx, obj.ID, obj.Container, obj.TenantID, obj.ScopeKind, obj.ScopeID); err != nil {
					rep.Failed++
					continue
				}
			}
		}
		if err := c.provider.Delete(ctx, obj.StorageKey); err != nil && !errors.Is(err, ErrNotFound) {
			rep.Failed++
			continue
		}
		if err := r.store.DeleteRecord(ctx, obj.ID); err != nil {
			rep.Failed++
			continue
		}
		rep.Deleted++
	}
	return rep, nil
}

// Container operates on a single named Blob Container.
type Container struct {
	registry *Registry
	cfg      ContainerConfig
	provider Provider
}

type boundedBuffer struct {
	buf *bytes.Buffer
	max int64
	n   int64
}

func (w *boundedBuffer) Write(p []byte) (int, error) {
	if w.max > 0 && int64(len(p)) > w.max-w.n {
		return 0, ErrObjectTooLarge
	}
	n, err := w.buf.Write(p)
	w.n += int64(n)
	return n, err
}

func (c *Container) owner(ctx context.Context) (tenantID, scopeKind, scopeID string, err error) {
	if !c.cfg.isMultiTenant() {
		return "_host", "host", "_host", nil
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return "", "", "", scope.ErrDenied
	}
	if b.Ref.TenantID == "_host" {
		return "", "", "", ErrInvalid
	}
	if !validKeySegment(b.Ref.TenantID) || !validKeySegment(b.Ref.Kind) || !validKeySegment(b.Ref.ID) {
		return "", "", "", ErrInvalid
	}
	return b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, nil
}

// Stage executes Phase 1 of two-phase upload: validates size limit, hashes
// SHA-256, atomically reserves quota and persists a StateStaged metadata row
// with StagingTTL FIRST (so crashes during upload remain discoverable by
// CollectOrphans), and then uploads bytes to Provider. Call Commit inside the
// business UOW to finalize.
func (c *Container) Stage(ctx context.Context, logicalName, contentType string, r io.Reader) (Object, error) {
	if ctx == nil || strings.TrimSpace(logicalName) == "" || r == nil {
		return Object{}, ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, err
	}

	// Enforce max size before buffering when the reader exposes its length,
	// and bound memory strictly via boundedBuffer while streaming.
	maxBytes := c.cfg.effectiveMaxObjectBytes()
	if sized, ok := r.(interface{ Len() int }); ok && int64(sized.Len()) > maxBytes {
		return Object{}, ErrObjectTooLarge
	}
	var buf bytes.Buffer
	bw := &boundedBuffer{buf: &buf, max: maxBytes}
	hasher := sha256.New()
	reader := r
	if maxBytes < math.MaxInt64 {
		reader = io.LimitReader(r, maxBytes+1)
	}
	n, err := io.Copy(io.MultiWriter(bw, hasher), reader)
	if err != nil {
		if errors.Is(err, ErrObjectTooLarge) {
			return Object{}, ErrObjectTooLarge
		}
		return Object{}, err
	}
	if n > maxBytes {
		return Object{}, ErrObjectTooLarge
	}

	limitBytes := int64(-1)
	if c.cfg.QuotaFeature != "" && c.registry.quota != nil && c.cfg.isMultiTenant() {
		limitBytes, err = c.registry.quota(ctx, tenantID, c.cfg.QuotaFeature)
		if err != nil {
			return Object{}, err
		}
	}

	id := rand.Text()
	storageKey := path.Join(tenantID, scopeKind, scopeID, c.cfg.Name, id)
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	now := c.registry.now().UTC()
	exp := now.Add(c.cfg.effectiveStagingTTL())
	obj := Object{
		ID:          id,
		Container:   c.cfg.Name,
		TenantID:    tenantID,
		ScopeKind:   scopeKind,
		ScopeID:     scopeID,
		LogicalName: strings.TrimSpace(logicalName),
		StorageKey:  storageKey,
		ContentType: contentType,
		SizeBytes:   n,
		SHA256:      hex.EncodeToString(hasher.Sum(nil)),
		State:       StateStaged,
		ExpiresAt:   &exp,
		CreatedAt:   now,
	}

	// Register StateStaged metadata (with atomic hard-quota reservation when
	// supported) BEFORE writing physical bytes so any mid-upload crash remains
	// tracked and reclaimable by CollectOrphans.
	if qStore, ok := c.registry.store.(QuotaReserveStore); ok {
		if err := qStore.ReserveAndInsertStaged(ctx, obj, limitBytes); err != nil {
			return Object{}, err
		}
	} else {
		if limitBytes >= 0 {
			usage, err := c.registry.store.Usage(ctx, c.cfg.Name, tenantID)
			if err != nil {
				return Object{}, err
			}
			if usage.CommittedBytes > limitBytes ||
				usage.StagedBytes > limitBytes-usage.CommittedBytes ||
				n > limitBytes-usage.CommittedBytes-usage.StagedBytes {
				return Object{}, fmt.Errorf("%w: quota limit %d exceeded", ErrQuotaExceeded, limitBytes)
			}
		}
		if err := c.registry.store.InsertStaged(ctx, obj); err != nil {
			return Object{}, err
		}
	}

	if err := c.provider.Put(ctx, storageKey, bytes.NewReader(buf.Bytes()), n, contentType); err != nil {
		cleanCtx := context.WithoutCancel(ctx)
		delErr := c.provider.Delete(cleanCtx, storageKey)
		if _, merr := c.registry.store.MarkDeleting(cleanCtx, obj.ID, c.cfg.Name, tenantID, scopeKind, scopeID); merr == nil {
			if delErr == nil || errors.Is(delErr, ErrNotFound) {
				_ = c.registry.store.DeleteRecord(cleanCtx, obj.ID)
			}
		}
		return Object{}, err
	}
	return obj, nil
}

// Commit executes Phase 2 of two-phase upload (typically inside a business UOW):
// transitions StateStaged -> StateCommitted for the exact owner.
func (c *Container) Commit(ctx context.Context, id string) (Object, error) {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return Object{}, ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, err
	}
	return c.registry.store.Commit(ctx, id, c.cfg.Name, tenantID, scopeKind, scopeID, c.registry.now().UTC())
}

// Open verifies exact owner & committed state, then opens the object stream.
func (c *Container) Open(ctx context.Context, id string) (Object, io.ReadCloser, error) {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return Object{}, nil, ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, nil, err
	}
	obj, found, err := c.registry.store.Get(ctx, id, c.cfg.Name, tenantID, scopeKind, scopeID)
	if err != nil {
		return Object{}, nil, err
	}
	if !found || obj.State != StateCommitted {
		return Object{}, nil, ErrNotFound
	}
	rc, err := c.provider.Get(ctx, obj.StorageKey)
	if err != nil {
		return Object{}, nil, err
	}
	return obj, rc, nil
}

// Provider returns the physical storage Provider bound to this container.
func (c *Container) Provider() Provider { return c.provider }

// Overwrite replaces an existing committed blob with new content. If an
// OverwritePolicy is attached to the Registry and returns preserveOld=true,
// the previous physical object is kept intact until reclaimed (for example via
// DeleteRecord after physical deletion). BeforeOverwrite executes before Commit
// so failures clean up the staged replacement without leaking a committed blob.
func (c *Container) Overwrite(ctx context.Context, existingID, logicalName, contentType string, r io.Reader) (Object, error) {
	if ctx == nil || strings.TrimSpace(existingID) == "" || strings.TrimSpace(logicalName) == "" || r == nil {
		return Object{}, ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, err
	}
	existing, found, err := c.registry.store.Get(ctx, existingID, c.cfg.Name, tenantID, scopeKind, scopeID)
	if err != nil {
		return Object{}, err
	}
	if !found || existing.State != StateCommitted {
		return Object{}, ErrNotFound
	}
	staged, err := c.Stage(ctx, logicalName, contentType, r)
	if err != nil {
		return Object{}, err
	}
	cleanupStaged := func() {
		_, _ = c.registry.store.MarkDeleting(ctx, staged.ID, c.cfg.Name, tenantID, scopeKind, scopeID)
	}
	preserveOld := false
	if c.registry.overwritePolicy != nil {
		preserveOld, err = c.registry.overwritePolicy.BeforeOverwrite(ctx, existing, staged)
		if err != nil {
			cleanupStaged()
			return Object{}, err
		}
	}
	if !preserveOld {
		if tr, ok := c.registry.store.(CommittedTransitionStore); ok {
			_, err = tr.MarkDeletingIfCommitted(ctx, existing.ID, c.cfg.Name, tenantID, scopeKind, scopeID)
		} else {
			_, err = c.registry.store.MarkDeleting(ctx, existing.ID, c.cfg.Name, tenantID, scopeKind, scopeID)
		}
		if err != nil {
			cleanupStaged()
			return Object{}, err
		}
	}
	replacement, err := c.Commit(ctx, staged.ID)
	if err != nil {
		cleanupStaged()
		return Object{}, err
	}
	return replacement, nil
}

// DeleteRecord removes the metadata record for id owned by the active scope
// (used after external physical cleanup such as modules/objectversioning/blob
// PruneCleanup so tenant quota is properly reclaimed). Returns nil if absent.
func (c *Container) DeleteRecord(ctx context.Context, id string) error {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return err
	}
	if _, err := c.registry.store.MarkDeleting(ctx, id, c.cfg.Name, tenantID, scopeKind, scopeID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	return c.registry.store.DeleteRecord(ctx, id)
}

// MarkDeleting marks an object for deletion (safe inside a UOW transaction);
// CollectOrphans subsequently removes physical bytes and metadata.
func (c *Container) MarkDeleting(ctx context.Context, id string) (Object, error) {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return Object{}, ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, err
	}
	return c.registry.store.MarkDeleting(ctx, id, c.cfg.Name, tenantID, scopeKind, scopeID)
}

// Usage returns committed and staged byte usage for the active tenant/container.
func (c *Container) Usage(ctx context.Context) (UsageSummary, error) {
	if ctx == nil {
		return UsageSummary{}, ErrInvalid
	}
	tenantID, _, _, err := c.owner(ctx)
	if err != nil {
		return UsageSummary{}, err
	}
	return c.registry.store.Usage(ctx, c.cfg.Name, tenantID)
}

// MemoryProvider is an in-memory Provider for unit tests.
type MemoryProvider struct {
	mu      sync.RWMutex
	objects map[string][]byte
}

func NewMemoryProvider() *MemoryProvider {
	return &MemoryProvider{objects: make(map[string][]byte)}
}

func (m *MemoryProvider) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	if key == "" || r == nil {
		return ErrInvalid
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.objects[key] = data
	m.mu.Unlock()
	return nil
}

func (m *MemoryProvider) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.RLock()
	data, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), data...))), nil
}

func (m *MemoryProvider) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	return nil
}

func (m *MemoryProvider) Exists(_ context.Context, key string) (bool, error) {
	m.mu.RLock()
	_, ok := m.objects[key]
	m.mu.RUnlock()
	return ok, nil
}

// MemoryMetadataStore is an in-memory MetadataStore for unit tests.
type MemoryMetadataStore struct {
	mu      sync.RWMutex
	objects map[string]Object
}

func NewMemoryMetadataStore() *MemoryMetadataStore {
	return &MemoryMetadataStore{objects: make(map[string]Object)}
}

func (m *MemoryMetadataStore) InsertStaged(_ context.Context, obj Object) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[obj.ID] = obj
	return nil
}

func (m *MemoryMetadataStore) ReserveAndInsertStaged(_ context.Context, obj Object, limitBytes int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limitBytes >= 0 {
		var committed, staged int64
		for _, cur := range m.objects {
			if cur.Container != obj.Container || cur.TenantID != obj.TenantID {
				continue
			}
			switch cur.State {
			case StateCommitted:
				committed += cur.SizeBytes
			case StateStaged:
				staged += cur.SizeBytes
			}
		}
		if committed > limitBytes || staged > limitBytes-committed || obj.SizeBytes > limitBytes-committed-staged {
			return fmt.Errorf("%w: quota limit %d exceeded", ErrQuotaExceeded, limitBytes)
		}
	}
	m.objects[obj.ID] = obj
	return nil
}

func (m *MemoryMetadataStore) Commit(_ context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.Container != container || obj.TenantID != tenantID || obj.ScopeKind != scopeKind || obj.ScopeID != scopeID {
		return Object{}, ErrNotFound
	}
	nowUTC := committedAt.UTC()
	if obj.State != StateStaged || (obj.ExpiresAt != nil && !obj.ExpiresAt.UTC().After(nowUTC)) {
		return Object{}, ErrStateConflict
	}
	obj.State = StateCommitted
	obj.ExpiresAt = nil
	obj.CommittedAt = &nowUTC
	m.objects[id] = obj
	return obj, nil
}

func (m *MemoryMetadataStore) Get(_ context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.objects[id]
	if !ok || obj.Container != container || obj.TenantID != tenantID || obj.ScopeKind != scopeKind || obj.ScopeID != scopeID {
		return Object{}, false, nil
	}
	return obj, true, nil
}

func (m *MemoryMetadataStore) MarkDeleting(_ context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.Container != container || obj.TenantID != tenantID || obj.ScopeKind != scopeKind || obj.ScopeID != scopeID {
		return Object{}, ErrNotFound
	}
	obj.State = StateDeleting
	m.objects[id] = obj
	return obj, nil
}

func (m *MemoryMetadataStore) MarkDeletingIfCommitted(_ context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.Container != container || obj.TenantID != tenantID || obj.ScopeKind != scopeKind || obj.ScopeID != scopeID {
		return Object{}, ErrNotFound
	}
	if obj.State != StateCommitted {
		return Object{}, ErrStateConflict
	}
	obj.State = StateDeleting
	m.objects[id] = obj
	return obj, nil
}

func (m *MemoryMetadataStore) ClaimExpiredStaged(_ context.Context, id string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.State != StateStaged || obj.ExpiresAt == nil || now.UTC().Before(obj.ExpiresAt.UTC()) {
		return false, nil
	}
	obj.State = StateDeleting
	m.objects[id] = obj
	return true, nil
}

func (m *MemoryMetadataStore) DeleteRecord(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if obj, ok := m.objects[id]; ok && obj.State == StateDeleting {
		delete(m.objects, id)
	}
	return nil
}

func (m *MemoryMetadataStore) ListOrphans(_ context.Context, now time.Time, limit int) ([]Object, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Object
	for _, obj := range m.objects {
		if len(out) >= limit {
			break
		}
		if obj.State == StateDeleting || (obj.State == StateStaged && obj.ExpiresAt != nil && !now.Before(*obj.ExpiresAt)) {
			out = append(out, obj)
		}
	}
	return out, nil
}

func (m *MemoryMetadataStore) Usage(_ context.Context, container, tenantID string) (UsageSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var u UsageSummary
	for _, obj := range m.objects {
		if obj.Container != container || obj.TenantID != tenantID {
			continue
		}
		switch obj.State {
		case StateCommitted:
			u.CommittedBytes += obj.SizeBytes
			u.ObjectCount++
		case StateStaged:
			u.StagedBytes += obj.SizeBytes
		}
	}
	return u, nil
}

var (
	_ Provider                 = (*MemoryProvider)(nil)
	_ MetadataStore            = (*MemoryMetadataStore)(nil)
	_ CommittedTransitionStore = (*MemoryMetadataStore)(nil)
	_ ExpiredStagedClaimStore  = (*MemoryMetadataStore)(nil)
	_ QuotaReserveStore        = (*MemoryMetadataStore)(nil)
)
