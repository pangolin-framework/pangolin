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
	"github.com/pangolin-framework/pangolin/persistence/uow"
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
	StateUploading State = "uploading"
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

// Object records metadata for one uploading, staged, committed, or deleting blob.
type Object struct {
	ID               string
	Container        string
	TenantID         string
	ScopeKind        string
	ScopeID          string
	LogicalName      string
	StorageKey       string
	ContentType      string
	SizeBytes        int64
	SHA256           string
	State            State
	UploadToken      string
	UploadLeaseUntil *time.Time
	ExpiresAt        *time.Time
	CreatedAt        time.Time
	CommittedAt      *time.Time
}

// UsageSummary reports byte and object totals for a tenant/container.
type UsageSummary struct {
	CommittedBytes int64
	StagedBytes    int64
	ObjectCount    int64
}

// GCReport summarizes one orphan garbage collection sweep. Fenced counts
// reclaimed uploads whose physical key was deleted but whose StateDeleting
// tombstone is retained until the late-write fence passes.
type GCReport struct {
	Scanned int
	Deleted int
	Failed  int
	Fenced  int
}

// MetadataStore persists blob lifecycle state, atomic hard-quota reservations,
// upload lease fencing, and usage statistics.
type MetadataStore interface {
	// ReserveAndInsertUploading atomically reserves tenant quota bytes (when
	// limitBytes >= 0) and persists a StateUploading metadata row with its
	// upload lease in a single serialized transaction.
	ReserveAndInsertUploading(ctx context.Context, obj Object, limitBytes int64) error
	// RenewUploadLease extends UploadLeaseUntil for an actively uploading row
	// holding uploadToken, returning ErrStateConflict if the lease expired or
	// the row left StateUploading.
	RenewUploadLease(ctx context.Context, id, uploadToken string, now, leaseUntil time.Time) error
	// CompleteUpload atomically transitions a StateUploading row holding
	// uploadToken into StateStaged with stagedExpiresAt. The upload lease is a
	// hard lease: the row must still satisfy UploadLeaseUntil > now. An expired
	// lease, a GC claim or a removed row returns ErrStateConflict, so promotion
	// and ClaimExpiredOrphan (UploadLeaseUntil <= now) are mutually exclusive.
	CompleteUpload(ctx context.Context, id, uploadToken string, now, stagedExpiresAt time.Time) error
	// AbandonUpload is called by the uploader after its Put returned. It moves
	// the StateUploading (or unreturned StateStaged after an ambiguous
	// CompleteUpload outcome) row holding uploadToken to StateDeleting, releases
	// its quota once and records lateWriteFenceUntil in UploadLeaseUntil. An
	// existing StateDeleting row keeps the later of its fence and
	// lateWriteFenceUntil. A missing row returns ErrNotFound; any other state
	// (such as StateCommitted or a mismatched token) returns ErrStateConflict.
	AbandonUpload(ctx context.Context, id, uploadToken string, now, lateWriteFenceUntil time.Time) error
	Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (Object, error)
	Get(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, bool, error)
	// MarkDeleting transitions an owned StateStaged or StateCommitted row into
	// StateDeleting (or returns an already-deleting row idempotently without
	// clearing its late-write fence). In-flight StateUploading rows are rejected
	// with ErrStateConflict so active upload leases cannot be stripped early.
	MarkDeleting(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error)
	// MarkDeletingIfCommitted atomically transitions a StateCommitted row to
	// StateDeleting, returning ErrStateConflict if the row is no longer committed.
	MarkDeletingIfCommitted(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (Object, error)
	// ClaimExpiredOrphan atomically transitions an expired StateStaged or
	// StateUploading row to StateDeleting and releases its reserved quota before
	// CollectOrphans deletes physical bytes. A claimed StateUploading row keeps
	// lateWriteFenceUntil in UploadLeaseUntil: its uploader may still land bytes,
	// so the tombstone must outlive that window. Staged rows get no fence.
	ClaimExpiredOrphan(ctx context.Context, id string, now, lateWriteFenceUntil time.Time) (bool, error)
	// FinalizeOrphan atomically removes a StateDeleting tombstone only when its
	// current late-write fence still equals observedFence and is absent or <= now.
	// If a concurrent AbandonUpload extended the fence, FinalizeOrphan leaves the
	// tombstone intact and returns (false, nil) for the next sweep.
	FinalizeOrphan(ctx context.Context, id string, observedFence *time.Time, now time.Time) (bool, error)
	// DeleteRecord removes an unfenced StateDeleting record (UploadLeaseUntil == nil).
	// Fenced tombstones must be removed through FinalizeOrphan after fence expiry.
	DeleteRecord(ctx context.Context, id string) error
	// ListOrphans returns expired staged/uploading rows and StateDeleting rows
	// whose late-write fence (UploadLeaseUntil) is absent or <= now.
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
	QuotaFeature   string        // Optional numeric feature name checked via QuotaChecker (requires WithQuotaChecker).
	MaxObjectBytes int64         // Optional per-object size limit (0 = DefaultMaxObjectBytes, 64 MiB).
	StagingTTL     time.Duration // Defaults to 1 hour when <= 0.
	// UploadLease is the upload-in-flight lease (defaults to min(StagingTTL, 5m)).
	// It is also the late-write fence kept after an upload is abandoned or
	// reclaimed: Stage cancels Provider.Put once its lease is lost, and the
	// Provider must stop applying a cancelled or failed Put within UploadLease/2.
	UploadLease time.Duration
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

func (c ContainerConfig) effectiveUploadLease() time.Duration {
	if c.UploadLease > 0 {
		return c.UploadLease
	}
	ttl := c.effectiveStagingTTL()
	if ttl < 5*time.Minute {
		return ttl
	}
	return 5 * time.Minute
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
	if strings.TrimSpace(cfg.QuotaFeature) != "" && cfg.isMultiTenant() && r.quota == nil {
		return fmt.Errorf("%w: container %q declares QuotaFeature %q without Registry QuotaChecker", ErrInvalid, cfg.Name, cfg.QuotaFeature)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.containers[cfg.Name]; exists {
		return fmt.Errorf("%w: duplicate container %q", ErrInvalid, cfg.Name)
	}
	r.containers[cfg.Name] = cfg
	return nil
}

// OverwritePolicy returns the optional OverwritePolicy configured on r.
func (r *Registry) OverwritePolicy() OverwritePolicy { return r.overwritePolicy }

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

// CollectOrphans physically deletes expired uploading/staged blobs and deleting
// blobs from their respective providers and removes their metadata records.
// A reclaimed upload keeps its StateDeleting tombstone behind a late-write
// fence (GCReport.Fenced); a later sweep deletes the key again and the record.
func (r *Registry) CollectOrphans(ctx context.Context, limit int) (GCReport, error) {
	if ctx == nil {
		return GCReport{}, ErrInvalid
	}
	if _, active := uow.Current(ctx); active {
		return GCReport{}, fmt.Errorf("%w: CollectOrphans must execute outside an active UOW", ErrStateConflict)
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
	for _, obj := range orphans {
		c, err := r.Container(obj.Container)
		if err != nil {
			rep.Failed++
			continue
		}
		fenced := false
		observedFence := obj.UploadLeaseUntil
		if obj.State == StateStaged || obj.State == StateUploading {
			// An expired upload may belong to a crashed or partitioned uploader
			// whose Put can still land. Keep its tombstone until that window ends.
			fenced = obj.State == StateUploading
			claimed, err := r.store.ClaimExpiredOrphan(ctx, obj.ID, now, now.Add(c.cfg.effectiveUploadLease()))
			if err != nil {
				rep.Failed++
				continue
			}
			if !claimed {
				// Concurrent CompleteUpload/Commit won or another GC worker already
				// claimed it; never delete physical bytes.
				continue
			}
			observedFence = nil
		}
		if err := c.provider.Delete(ctx, obj.StorageKey); err != nil && !errors.Is(err, ErrNotFound) {
			rep.Failed++
			continue
		}
		if fenced {
			// The next sweep after the fence deletes the key again and only then
			// removes the record, so a late Put never outlives every tombstone.
			rep.Fenced++
			continue
		}
		deleted, err := r.store.FinalizeOrphan(ctx, obj.ID, observedFence, now)
		if err != nil {
			rep.Failed++
			continue
		}
		if deleted {
			rep.Deleted++
		}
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

// Stage executes Phase 1 of two-phase upload OUTSIDE any active UOW:
// validates size limit, hashes SHA-256, atomically reserves hard quota and
// inserts a leased StateUploading metadata row FIRST, uploads bytes to
// Provider, and atomically CAS-transitions StateUploading -> StateStaged via
// uploadToken fencing. If GC reclaimed an expired upload before Provider.Put
// completed, CompleteUpload fails with ErrStateConflict and Stage immediately
// deletes the late physical bytes. Call Commit inside the business UOW to
// finalize.
func (c *Container) Stage(ctx context.Context, logicalName, contentType string, r io.Reader) (Object, error) {
	if ctx == nil || strings.TrimSpace(logicalName) == "" || r == nil {
		return Object{}, ErrInvalid
	}
	if _, inUOW := uow.Current(ctx); inUOW {
		return Object{}, fmt.Errorf("%w: Stage must execute outside an active UOW", ErrStateConflict)
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return Object{}, err
	}
	if strings.TrimSpace(c.cfg.QuotaFeature) != "" && c.cfg.isMultiTenant() && c.registry.quota == nil {
		return Object{}, fmt.Errorf("%w: container %q declares QuotaFeature %q without Registry QuotaChecker", ErrInvalid, c.cfg.Name, c.cfg.QuotaFeature)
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
	if strings.TrimSpace(c.cfg.QuotaFeature) != "" && c.cfg.isMultiTenant() {
		limitBytes, err = c.registry.quota(ctx, tenantID, c.cfg.QuotaFeature)
		if err != nil {
			return Object{}, err
		}
	}

	id := rand.Text()
	uploadToken := rand.Text()
	storageKey := path.Join(tenantID, scopeKind, scopeID, c.cfg.Name, id)
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	now := c.registry.now().UTC()
	leaseUntil := now.Add(c.cfg.effectiveUploadLease())
	exp := now.Add(c.cfg.effectiveStagingTTL())
	obj := Object{
		ID:               id,
		Container:        c.cfg.Name,
		TenantID:         tenantID,
		ScopeKind:        scopeKind,
		ScopeID:          scopeID,
		LogicalName:      strings.TrimSpace(logicalName),
		StorageKey:       storageKey,
		ContentType:      contentType,
		SizeBytes:        n,
		SHA256:           hex.EncodeToString(hasher.Sum(nil)),
		State:            StateUploading,
		UploadToken:      uploadToken,
		UploadLeaseUntil: &leaseUntil,
		ExpiresAt:        &exp,
		CreatedAt:        now,
	}

	// Register StateUploading metadata with atomic hard-quota reservation
	// BEFORE writing physical bytes so any mid-upload crash remains tracked and
	// reclaimable by CollectOrphans, while active uploads are fenced from GC.
	if err := c.registry.store.ReserveAndInsertUploading(ctx, obj, limitBytes); err != nil {
		return Object{}, err
	}

	const stageCleanupTimeout = 10 * time.Second
	uploadLease := c.cfg.effectiveUploadLease()
	putErr := func() error {
		// Put stops once the lease can no longer be confirmed, so a live but
		// partitioned uploader never keeps writing after GC may reclaim its row.
		putCtx, cancelPut := context.WithCancel(ctx)
		defer cancelPut()
		renewCtx, cancelRenew := context.WithCancel(putCtx)
		var renewWG sync.WaitGroup
		if interval := uploadLease / 2; interval > 0 {
			tc := clock.EffectiveTimer(c.registry.clock)
			ticker := tc.NewTicker(interval)
			renewWG.Add(1)
			go func() {
				defer renewWG.Done()
				defer ticker.Stop()
				confirmedUntil := leaseUntil
				for {
					select {
					case <-renewCtx.Done():
						return
					case <-ticker.C():
						renewNow := c.registry.now().UTC()
						next := renewNow.Add(uploadLease)
						rerr := c.registry.store.RenewUploadLease(renewCtx, obj.ID, uploadToken, renewNow, next)
						switch {
						case rerr == nil:
							confirmedUntil = next
						case errors.Is(rerr, ErrStateConflict) || !renewNow.Before(confirmedUntil):
							cancelPut()
							return
						}
					}
				}
			}()
		}
		defer func() {
			cancelRenew()
			renewWG.Wait()
		}()
		return c.provider.Put(putCtx, storageKey, bytes.NewReader(buf.Bytes()), n, contentType)
	}()
	if putErr != nil {
		// A failed or cancelled Put has an unknown remote outcome: keep a fenced
		// tombstone so GC deletes any bytes the provider applies afterwards.
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stageCleanupTimeout)
		cleanupErr := c.cleanupUpload(cleanCtx, obj, true)
		cancel()
		return Object{}, errors.Join(putErr, cleanupErr)
	}

	// Atomically promote StateUploading -> StateStaged under uploadToken fencing
	// and the hard upload lease. If the lease expired or GC already claimed the
	// row, remove the physical bytes this completed Put wrote and fail closed.
	completeNow := c.registry.now().UTC()
	stagedExp := completeNow.Add(c.cfg.effectiveStagingTTL())
	if err := c.registry.store.CompleteUpload(ctx, obj.ID, uploadToken, completeNow, stagedExp); err != nil {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stageCleanupTimeout)
		cleanupErr := c.cleanupUpload(cleanCtx, obj, false)
		cancel()
		return Object{}, errors.Join(err, cleanupErr)
	}
	obj.State = StateStaged
	obj.UploadToken = ""
	obj.UploadLeaseUntil = nil
	obj.ExpiresAt = &stagedExp
	return obj, nil
}

// cleanupUpload runs after this uploader's Put returned. putUnknown reports
// that the provider may still apply the write (failed or cancelled Put); the
// tombstone then keeps a late-write fence so GC deletes the key again after it.
// A completed Put cannot land later, so its tombstone is removed at once.
func (c *Container) cleanupUpload(ctx context.Context, obj Object, putUnknown bool) error {
	now := c.registry.now().UTC()
	fence := now
	if putUnknown {
		fence = now.Add(c.cfg.effectiveUploadLease())
	}
	abandonErr := c.registry.store.AbandonUpload(ctx, obj.ID, obj.UploadToken, now, fence)
	if abandonErr != nil && !errors.Is(abandonErr, ErrNotFound) {
		// Ownership of destructive cleanup could not be confirmed (for example,
		// CompleteUpload committed and another writer already promoted the row,
		// or the metadata store is unreachable). Leave bytes for reconciliation.
		return abandonErr
	}
	delErr := c.provider.Delete(ctx, obj.StorageKey)
	if errors.Is(delErr, ErrNotFound) {
		delErr = nil
	}
	if errors.Is(abandonErr, ErrNotFound) {
		// GC already removed the record. Restore a tombstone when the delete
		// failed or bytes may still land, so the next GC can finish the job.
		if delErr == nil && !putUnknown {
			return nil
		}
		obj.State, obj.UploadToken, obj.UploadLeaseUntil = StateDeleting, "", nil
		if putUnknown {
			obj.UploadLeaseUntil = &fence
		}
		return errors.Join(delErr, c.registry.store.ReserveAndInsertUploading(ctx, obj, -1))
	}
	if delErr != nil || putUnknown {
		// The durable StateDeleting tombstone stays for the next GC sweep.
		return delErr
	}
	_, finErr := c.registry.store.FinalizeOrphan(ctx, obj.ID, &fence, fence)
	return finErr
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

// Overwrite replaces an existing committed blob with new content outside any
// active UOW (for transactional replacement inside a business UOW, call Stage
// outside the UOW and then OverwriteFromStaged inside the UOW).
func (c *Container) Overwrite(ctx context.Context, existingID, logicalName, contentType string, r io.Reader) (Object, error) {
	if ctx == nil || strings.TrimSpace(existingID) == "" || strings.TrimSpace(logicalName) == "" || r == nil {
		return Object{}, ErrInvalid
	}
	if _, inUOW := uow.Current(ctx); inUOW {
		return Object{}, fmt.Errorf("%w: Overwrite must execute outside an active UOW; use Stage + OverwriteFromStaged", ErrStateConflict)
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
	return c.overwriteStaged(ctx, tenantID, scopeKind, scopeID, existing, staged)
}

// OverwriteFromStaged atomically replaces existingID with a previously staged
// object (safe to execute inside an active ReadWrite UOW after Stage completed
// outside the UOW).
func (c *Container) OverwriteFromStaged(ctx context.Context, existingID, stagedID string) (Object, error) {
	if ctx == nil || strings.TrimSpace(existingID) == "" || strings.TrimSpace(stagedID) == "" {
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
	staged, found, err := c.registry.store.Get(ctx, stagedID, c.cfg.Name, tenantID, scopeKind, scopeID)
	if err != nil {
		return Object{}, err
	}
	if !found {
		return Object{}, ErrNotFound
	}
	if staged.State != StateStaged {
		return Object{}, ErrStateConflict
	}
	return c.overwriteStaged(ctx, tenantID, scopeKind, scopeID, existing, staged)
}

func (c *Container) overwriteStaged(ctx context.Context, tenantID, scopeKind, scopeID string, existing, staged Object) (Object, error) {
	cleanupStaged := func() {
		_, _ = c.registry.store.MarkDeleting(ctx, staged.ID, c.cfg.Name, tenantID, scopeKind, scopeID)
	}
	preserveOld := false
	if c.registry.overwritePolicy != nil {
		var err error
		preserveOld, err = c.registry.overwritePolicy.BeforeOverwrite(ctx, existing, staged)
		if err != nil {
			cleanupStaged()
			return Object{}, err
		}
	}
	if atomicStore, ok := c.registry.store.(interface {
		Replace(context.Context, Object, Object, bool, time.Time) (Object, error)
	}); ok {
		replacement, err := atomicStore.Replace(ctx, existing, staged, preserveOld, c.registry.now())
		if err != nil {
			if sc, active := uow.Current(ctx); active {
				if markErr := sc.SetRollbackOnly(err); markErr != nil {
					err = errors.Join(err, markErr)
				}
			}
			return Object{}, err
		}
		return replacement, nil
	}
	if _, active := uow.Current(ctx); !active {
		return Object{}, fmt.Errorf("%w: metadata store requires a business UOW for atomic replacement", ErrStateConflict)
	}
	if !preserveOld {
		if _, err := c.registry.store.MarkDeletingIfCommitted(ctx, existing.ID, c.cfg.Name, tenantID, scopeKind, scopeID); err != nil {
			cleanupStaged()
			return Object{}, err
		}
	}
	replacement, err := c.Commit(ctx, staged.ID)
	if err != nil {
		if sc, active := uow.Current(ctx); active {
			if markErr := sc.SetRollbackOnly(err); markErr != nil {
				err = errors.Join(err, markErr)
			}
		}
		cleanupStaged()
		return Object{}, err
	}
	return replacement, nil
}

// DeleteRecord removes the metadata record for id owned by the active scope
// once physical bytes have been removed and no active upload lease or
// late-write fence remains. Returns nil if absent, or ErrStateConflict if id
// is still uploading or protected by an unexpired late-write fence.
func (c *Container) DeleteRecord(ctx context.Context, id string) error {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return ErrInvalid
	}
	tenantID, scopeKind, scopeID, err := c.owner(ctx)
	if err != nil {
		return err
	}
	marked, err := c.registry.store.MarkDeleting(ctx, id, c.cfg.Name, tenantID, scopeKind, scopeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if marked.UploadLeaseUntil != nil {
		now := c.registry.now().UTC()
		if marked.UploadLeaseUntil.UTC().After(now) {
			return ErrStateConflict
		}
		deleted, err := c.registry.store.FinalizeOrphan(ctx, id, marked.UploadLeaseUntil, now)
		if err != nil {
			return err
		}
		if !deleted {
			return ErrStateConflict
		}
		return nil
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

func (m *MemoryMetadataStore) ReserveAndInsertUploading(_ context.Context, obj Object, limitBytes int64) error {
	if obj.ID == "" || obj.Container == "" || obj.SizeBytes < 0 {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if limitBytes >= 0 && (obj.State == StateUploading || obj.State == StateStaged || obj.State == StateCommitted) {
		var committed, staged int64
		for _, cur := range m.objects {
			if cur.Container != obj.Container || cur.TenantID != obj.TenantID {
				continue
			}
			switch cur.State {
			case StateCommitted:
				committed += cur.SizeBytes
			case StateStaged, StateUploading:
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

func (m *MemoryMetadataStore) RenewUploadLease(_ context.Context, id, uploadToken string, now, leaseUntil time.Time) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || !leaseUntil.After(now) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.State != StateUploading || obj.UploadToken != uploadToken || obj.UploadLeaseUntil == nil || !obj.UploadLeaseUntil.UTC().After(now.UTC()) {
		return ErrStateConflict
	}
	lu := leaseUntil.UTC()
	obj.UploadLeaseUntil = &lu
	m.objects[id] = obj
	return nil
}

func (m *MemoryMetadataStore) CompleteUpload(_ context.Context, id, uploadToken string, now, stagedExpiresAt time.Time) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || !stagedExpiresAt.After(now) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.State != StateUploading || obj.UploadToken != uploadToken || obj.UploadLeaseUntil == nil || !obj.UploadLeaseUntil.UTC().After(now.UTC()) {
		return ErrStateConflict
	}
	exp := stagedExpiresAt.UTC()
	obj.State = StateStaged
	obj.UploadLeaseUntil = nil
	obj.ExpiresAt = &exp
	m.objects[id] = obj
	return nil
}

func (m *MemoryMetadataStore) AbandonUpload(_ context.Context, id, uploadToken string, now, lateWriteFenceUntil time.Time) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || lateWriteFenceUntil.Before(now) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok {
		return ErrNotFound
	}
	fence := lateWriteFenceUntil.UTC()
	switch {
	case (obj.State == StateUploading || obj.State == StateStaged) && obj.UploadToken == uploadToken:
		obj.State, obj.UploadToken, obj.UploadLeaseUntil = StateDeleting, "", &fence
	case obj.State == StateDeleting:
		if obj.UploadLeaseUntil == nil || obj.UploadLeaseUntil.Before(fence) {
			obj.UploadLeaseUntil = &fence
		}
	default:
		return ErrStateConflict
	}
	m.objects[id] = obj
	return nil
}

func (m *MemoryMetadataStore) Replace(_ context.Context, old, staged Object, preserve bool, now time.Time) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.objects[old.ID]
	b, found := m.objects[staged.ID]
	if !ok || !found {
		return Object{}, ErrNotFound
	}
	if a.ID == b.ID || a.State != StateCommitted || b.State != StateStaged || a.Container != b.Container || a.TenantID != b.TenantID || a.ScopeKind != b.ScopeKind || a.ScopeID != b.ScopeID || (b.ExpiresAt != nil && !b.ExpiresAt.After(now)) {
		return Object{}, ErrStateConflict
	}
	if !preserve {
		a.State = StateDeleting
		a.UploadToken = ""
		m.objects[a.ID] = a
	}
	b.State, b.UploadToken, b.ExpiresAt, b.CommittedAt = StateCommitted, "", nil, &now
	m.objects[b.ID] = b
	return b, nil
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
	obj.UploadToken = ""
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
	if obj.State == StateDeleting {
		// Same as the SQL stores: never clear an existing late-write fence.
		return obj, nil
	}
	if obj.State != StateStaged && obj.State != StateCommitted {
		return Object{}, ErrStateConflict
	}
	obj.State = StateDeleting
	obj.UploadToken = ""
	obj.UploadLeaseUntil = nil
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
	obj.UploadToken = ""
	obj.UploadLeaseUntil = nil
	m.objects[id] = obj
	return obj, nil
}

func (m *MemoryMetadataStore) ClaimExpiredOrphan(_ context.Context, id string, now, lateWriteFenceUntil time.Time) (bool, error) {
	if lateWriteFenceUntil.Before(now) {
		return false, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok {
		return false, nil
	}
	nowUTC := now.UTC()
	var fence *time.Time
	switch obj.State {
	case StateStaged:
		if obj.ExpiresAt == nil || nowUTC.Before(obj.ExpiresAt.UTC()) {
			return false, nil
		}
	case StateUploading:
		if obj.UploadLeaseUntil == nil || nowUTC.Before(obj.UploadLeaseUntil.UTC()) {
			return false, nil
		}
		f := lateWriteFenceUntil.UTC()
		fence = &f
	default:
		return false, nil
	}
	obj.State = StateDeleting
	obj.UploadToken = ""
	obj.UploadLeaseUntil = fence
	m.objects[id] = obj
	return true, nil
}

func (m *MemoryMetadataStore) FinalizeOrphan(_ context.Context, id string, observedFence *time.Time, now time.Time) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[id]
	if !ok || obj.State != StateDeleting {
		return false, nil
	}
	nowUTC := now.UTC()
	if observedFence == nil {
		if obj.UploadLeaseUntil != nil {
			return false, nil
		}
	} else {
		obsUTC := observedFence.UTC()
		if obj.UploadLeaseUntil == nil || !obj.UploadLeaseUntil.UTC().Equal(obsUTC) || obj.UploadLeaseUntil.UTC().After(nowUTC) {
			return false, nil
		}
	}
	delete(m.objects, id)
	return true, nil
}

func (m *MemoryMetadataStore) DeleteRecord(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if obj, ok := m.objects[id]; ok && obj.State == StateDeleting && obj.UploadLeaseUntil == nil {
		delete(m.objects, id)
	}
	return nil
}

func (m *MemoryMetadataStore) ListOrphans(_ context.Context, now time.Time, limit int) ([]Object, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	nowUTC := now.UTC()
	var out []Object
	for _, obj := range m.objects {
		if len(out) >= limit {
			break
		}
		if (obj.State == StateDeleting && (obj.UploadLeaseUntil == nil || !nowUTC.Before(obj.UploadLeaseUntil.UTC()))) ||
			(obj.State == StateStaged && obj.ExpiresAt != nil && !nowUTC.Before(obj.ExpiresAt.UTC())) ||
			(obj.State == StateUploading && obj.UploadLeaseUntil != nil && !nowUTC.Before(obj.UploadLeaseUntil.UTC())) {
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
		case StateStaged, StateUploading:
			u.StagedBytes += obj.SizeBytes
		}
	}
	return u, nil
}

var (
	_ Provider      = (*MemoryProvider)(nil)
	_ MetadataStore = (*MemoryMetadataStore)(nil)
)
