// Package filemanagement implements a virtual file/directory tree backed by
// platform/blob with short-UOW quota reservations (403 QUOTA_EXCEEDED),
// non-transactional streaming uploads, content/malware validation hooks,
// zero-copy directory moves/renames, trash with rootsOnly subtree collapse,
// and decoupled objectversioning/sharelink bridges.
package filemanagement

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type EntryKind string

const (
	KindFile      EntryKind = "file"
	KindDirectory EntryKind = "directory"
)

type EntryState string

const (
	StatePending EntryState = "pending"
	StateReady   EntryState = "ready"
	StateFailed  EntryState = "failed"
)

type ConflictPolicy string

const (
	ConflictFail       ConflictPolicy = "fail"
	ConflictAutoRename ConflictPolicy = "auto_rename"
	ConflictOverwrite  ConflictPolicy = "overwrite"
)

var (
	ErrInvalid       = fmErr{code: "FM_INVALID", status: http.StatusBadRequest}
	ErrNotFound      = fmErr{code: "FM_NOT_FOUND", status: http.StatusNotFound}
	ErrConflict      = fmErr{code: "FM_CONFLICT", status: http.StatusConflict}
	ErrQuotaExceeded = fmErr{code: "QUOTA_EXCEEDED", status: http.StatusForbidden}
	ErrTooLarge      = fmErr{code: "FM_FILE_TOO_LARGE", status: http.StatusRequestEntityTooLarge}
	ErrScanRejected  = fmErr{code: "FM_CONTENT_REJECTED", status: http.StatusUnprocessableEntity}
	ErrTxForbidden   = fmErr{code: "FM_BLOB_IO_IN_TX", status: http.StatusConflict}
)

type fmErr struct {
	code   string
	status int
}

func (e fmErr) Error() string   { return e.code }
func (e fmErr) Code() string    { return e.code }
func (e fmErr) HTTPStatus() int { return e.status }

// Entry represents one virtual file or directory node. StorageKey is internal
// and omitted from JSON transport responses.
type Entry struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id"`
	ScopeKind      string     `json:"scope_kind"`
	ScopeID        string     `json:"scope_id"`
	Kind           EntryKind  `json:"kind"`
	ParentID       string     `json:"parent_id,omitempty"`
	Name           string     `json:"name"`
	NormalizedName string     `json:"normalized_name"`
	StorageKey     string     `json:"-"`
	ContentType    string     `json:"content_type,omitempty"`
	SizeBytes      int64      `json:"size_bytes"`
	SHA256         string     `json:"sha256,omitempty"`
	State          EntryState `json:"state"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	DeletedBatchAt *time.Time `json:"deleted_batch_at,omitempty"`
	CreatedBy      string     `json:"created_by,omitempty"`
	Version        int64      `json:"version"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Reservation tracks hard quota bytes reserved before streaming Blob I/O.
type Reservation struct {
	ID            string
	TenantID      string
	ScopeKind     string
	ScopeID       string
	EntryID       string
	ReservedBytes int64
	PrincipalID   string
	State         string
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

// ContentValidator validates uploaded content (MIME magic header, policy, or AV scan).
type ContentValidator interface {
	Validate(ctx context.Context, declaredContentType string, header []byte, storageKey string) error
}

// MagicHeaderValidator checks basic MIME sniffing consistency against declared types.
type MagicHeaderValidator struct{}

func (MagicHeaderValidator) Validate(_ context.Context, declared string, header []byte, _ string) error {
	if len(header) == 0 || declared == "" {
		return nil
	}
	sniffed := http.DetectContentType(header)
	decl := strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if (decl == "image/png" || decl == "image/jpeg" || decl == "application/pdf") &&
		!strings.HasPrefix(sniffed, decl) {
		return fmt.Errorf("%w: declared %s does not match detected %s", ErrScanRejected, decl, sniffed)
	}
	return nil
}

// PresignedUploadPort is the optional S3/object-storage direct-upload port.
type PresignedUploadPort interface {
	PresignPut(ctx context.Context, storageKey, contentType string, maxBytes int64, ttl time.Duration) (string, error)
}

// NormalizeName lowercases and trims sibling names for case-insensitive uniqueness.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// ActiveNameKey builds the NUL-free, fixed-length cross-database unique key
// for active ready siblings using a length-prefixed SHA-256 digest.
func ActiveNameKey(parentID, name string) string {
	norm := NormalizeName(name)
	h := sha256.New()
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(parentID)))
	h.Write(lenBuf[:])
	h.Write([]byte(parentID))
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(norm)))
	h.Write(lenBuf[:])
	h.Write([]byte(norm))
	return hex.EncodeToString(h.Sum(nil))
}

// ValidName rejects empty, slash-containing, or traversal names.
func ValidName(name string) bool {
	t := strings.TrimSpace(name)
	return t != "" && t != "." && t != ".." && !strings.ContainsAny(t, `/\`) && len(t) <= 255
}

// Store persists virtual file entries, quotas, and reservations.
type Store interface {
	CreateDirectory(ctx context.Context, e Entry) error
	GetEntry(ctx context.Context, id string) (Entry, bool, error)
	ListChildren(ctx context.Context, parentID string) ([]Entry, error)
	FindActiveByName(ctx context.Context, parentID, normalizedName string) (Entry, bool, error)
	ReserveUpload(ctx context.Context, entry Entry, res Reservation, quotaLimitBytes int64) error
	FinalizeUpload(ctx context.Context, entryID, resID string, sizeBytes int64, sha string, contentType string, policy ConflictPolicy, now time.Time) (Entry, string, error)
	FailUpload(ctx context.Context, entryID, resID string, now time.Time) error
	MoveEntry(ctx context.Context, id, newParentID, newName string, now time.Time) (Entry, error)
	SoftDeleteSubtree(ctx context.Context, id string, batchAt time.Time) (int64, error)
	ListTrash(ctx context.Context, rootsOnly bool) ([]Entry, error)
	RestoreBatch(ctx context.Context, batchAt time.Time, now time.Time) (int64, error)
}

// A 255-byte name can expand sixfold in JSON before base64 encoding.
// Reserve space for the entry ID, binding and envelope as well.
const childrenCursorLimit = 4096

// EntryCursor identifies the last directory child returned in
// (kind DESC, normalized_name ASC, id ASC) order.
type EntryCursor struct {
	Kind           EntryKind `json:"k"`
	NormalizedName string    `json:"n"`
	ID             string    `json:"i"`
}

// TrashCursor identifies the last trashed entry returned in
// (deleted_batch_at DESC, id ASC) order.
type TrashCursor struct {
	DeletedBatchAt time.Time `json:"b"`
	ID             string    `json:"i"`
}

// ChildrenPageQuery specifies a bounded SQL page query for directory children.
type ChildrenPageQuery struct {
	ParentID string
	Limit    int
	Offset   int
	After    *EntryCursor
}

// TrashPageQuery specifies a bounded SQL page query for trash entries.
type TrashPageQuery struct {
	RootsOnly bool
	Limit     int
	Offset    int
	After     *TrashCursor
}

// PagedStore is optionally implemented by Store backends that paginate
// directory children and trash directly in the database.
type PagedStore interface {
	ListChildrenPage(ctx context.Context, q ChildrenPageQuery) ([]Entry, int64, error)
	ListTrashPage(ctx context.Context, q TrashPageQuery) ([]Entry, int64, error)
}

// UploadRequest configures a two-phase non-transactional streaming upload.
type UploadRequest struct {
	ParentID        string
	Name            string
	ContentType     string
	ExpectedMaxSize int64
	ConflictPolicy  ConflictPolicy
	Reader          io.Reader
}

// VisibilityFilter reports whether the caller may browse entry in list views.
type VisibilityFilter func(ctx context.Context, entry Entry) bool

// CleanupReport summarizes expired reservations released and trash purged.
type CleanupReport struct {
	ReservationsReleased int64
	TrashPurged          int64
	BlobsDeleted         int64
}

// CleanupStore is optionally implemented by stores supporting expired
// reservation reclamation and expired trash purging.
type CleanupStore interface {
	ReclaimExpiredReservations(ctx context.Context, now time.Time) (int64, error)
	PurgeExpiredTrash(ctx context.Context, cutoff time.Time) ([]string, int64, error)
}

// Service orchestrates virtual file operations outside long DB transactions.
type Service struct {
	store      Store
	blobs      blob.Provider
	uowMgr     uow.UnitOfWorkManager
	quotaFn    func(context.Context) (int64, error)
	validator  ContentValidator
	visibility VisibilityFilter
	clock      clock.Clock
	resTTL     time.Duration
}

type Option func(*Service)

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func WithQuotaLimitFunc(fn func(context.Context) (int64, error)) Option {
	return func(s *Service) { s.quotaFn = fn }
}

func WithContentValidator(v ContentValidator) Option {
	return func(s *Service) { s.validator = v }
}

func WithVisibilityFilter(fn VisibilityFilter) Option {
	return func(s *Service) { s.visibility = fn }
}

func NewService(store Store, blobs blob.Provider, uowMgr uow.UnitOfWorkManager, opts ...Option) (*Service, error) {
	if store == nil || blobs == nil || uowMgr == nil {
		return nil, ErrInvalid
	}
	s := &Service{
		store:     store,
		blobs:     blobs,
		uowMgr:    uowMgr,
		validator: MagicHeaderValidator{},
		resTTL:    15 * time.Minute,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

// CreateDirectory creates a virtual directory inside a short writable UOW.
func (s *Service) CreateDirectory(ctx context.Context, parentID, name string) (Entry, error) {
	if !ValidName(name) {
		return Entry{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Entry{}, scope.ErrDenied
	}
	now := s.now()
	entry := Entry{
		ID:             "fmd_" + rand.Text(),
		TenantID:       b.Ref.TenantID,
		ScopeKind:      b.Ref.Kind,
		ScopeID:        b.Ref.ID,
		Kind:           KindDirectory,
		ParentID:       strings.TrimSpace(parentID),
		Name:           strings.TrimSpace(name),
		NormalizedName: NormalizeName(name),
		State:          StateReady,
		CreatedBy:      b.Principal.ID,
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return s.store.CreateDirectory(txCtx, entry)
	})
	if err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// Upload performs Short UOW 1 (reserve quota) -> external streaming Blob Put +
// content/malware validation -> Short UOW 2 (finalize or fail+cleanup).
// Explicitly refuses to run inside an already-open DB transaction!
func (s *Service) Upload(ctx context.Context, req UploadRequest) (Entry, error) {
	if ctx == nil || !ValidName(req.Name) || req.Reader == nil || req.ExpectedMaxSize <= 0 || req.ExpectedMaxSize == math.MaxInt64 {
		return Entry{}, ErrInvalid
	}
	if err := uow.Check(ctx, false); err == nil {
		return Entry{}, ErrTxForbidden
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return Entry{}, scope.ErrDenied
	}
	policy := req.ConflictPolicy
	if policy == "" {
		policy = ConflictFail
	}
	quotaLimit := int64(-1)
	if s.quotaFn != nil {
		q, err := s.quotaFn(ctx)
		if err != nil {
			return Entry{}, err
		}
		quotaLimit = q
	}
	now := s.now()
	entryID := "fmf_" + rand.Text()
	resID := "fmr_" + rand.Text()
	storageKey := fmt.Sprintf("fm/%s/%s/%s/%s", b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, entryID)
	entry := Entry{
		ID:             entryID,
		TenantID:       b.Ref.TenantID,
		ScopeKind:      b.Ref.Kind,
		ScopeID:        b.Ref.ID,
		Kind:           KindFile,
		ParentID:       strings.TrimSpace(req.ParentID),
		Name:           strings.TrimSpace(req.Name),
		NormalizedName: NormalizeName(req.Name),
		StorageKey:     storageKey,
		ContentType:    strings.TrimSpace(req.ContentType),
		State:          StatePending,
		CreatedBy:      b.Principal.ID,
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	res := Reservation{
		ID:            resID,
		TenantID:      b.Ref.TenantID,
		ScopeKind:     b.Ref.Kind,
		ScopeID:       b.Ref.ID,
		EntryID:       entryID,
		ReservedBytes: req.ExpectedMaxSize,
		PrincipalID:   b.Principal.ID,
		State:         "active",
		ExpiresAt:     now.Add(s.resTTL),
		CreatedAt:     now,
	}

	// Short UOW 1: reserve quota + pending entry.
	if err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return s.store.ReserveUpload(txCtx, entry, res, quotaLimit)
	}); err != nil {
		return Entry{}, err
	}

	failAndClean := func(cause error) (Entry, error) {
		_ = s.blobs.Delete(context.WithoutCancel(ctx), storageKey)
		_ = s.uowMgr.Within(context.WithoutCancel(ctx), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
			return s.store.FailUpload(txCtx, entryID, resID, s.now())
		})
		return Entry{}, cause
	}

	// Outside transaction: read bounded by ReservedBytes + 1 to detect oversized streams.
	limited := io.LimitReader(req.Reader, req.ExpectedMaxSize+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return failAndClean(err)
	}
	if int64(len(raw)) > req.ExpectedMaxSize {
		return failAndClean(ErrTooLarge)
	}
	if s.validator != nil {
		head := raw
		if len(head) > 512 {
			head = head[:512]
		}
		if err := s.validator.Validate(ctx, entry.ContentType, head, storageKey); err != nil {
			return failAndClean(err)
		}
	}
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])
	if err := s.blobs.Put(ctx, storageKey, bytes.NewReader(raw), int64(len(raw)), entry.ContentType); err != nil {
		return failAndClean(err)
	}

	// Short UOW 2: finalize to Ready, consume reservation, update quota ledger.
	var (
		final  Entry
		oldKey string
	)
	if err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var fErr error
		final, oldKey, fErr = s.store.FinalizeUpload(txCtx, entryID, resID, int64(len(raw)), shaHex, entry.ContentType, policy, s.now())
		return fErr
	}); err != nil {
		// Ambiguous commit outcome: preserve the uploaded blob until reconciled.
		if errors.Is(err, uow.ErrCommitUnknown) {
			return Entry{}, err
		}
		return failAndClean(err)
	}
	if oldKey != "" && oldKey != storageKey {
		_ = s.blobs.Delete(context.WithoutCancel(ctx), oldKey)
	}
	return final, nil
}

func (s *Service) Move(ctx context.Context, id, newParentID, newName string) (Entry, error) {
	if !ValidName(newName) || strings.TrimSpace(id) == "" {
		return Entry{}, ErrInvalid
	}
	var moved Entry
	err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var mErr error
		moved, mErr = s.store.MoveEntry(txCtx, id, strings.TrimSpace(newParentID), strings.TrimSpace(newName), s.now())
		return mErr
	})
	return moved, err
}

func (s *Service) DeleteSoft(ctx context.Context, id string) (int64, error) {
	var n int64
	err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var dErr error
		n, dErr = s.store.SoftDeleteSubtree(txCtx, id, s.now())
		return dErr
	})
	return n, err
}

func (s *Service) ListTrash(ctx context.Context, rootsOnly bool) ([]Entry, error) {
	return s.store.ListTrash(ctx, rootsOnly)
}

// ListTrashPage returns a bounded page of trashed entries in the active scope
// ordered by (deleted_batch_at DESC, id ASC). Cursors are bound to the scope
// and rootsOnly flag so cross-scope or cross-mode replay fails closed.
func (s *Service) ListTrashPage(ctx context.Context, rootsOnly bool, req paging.PageRequest) (paging.PageResult[Entry], error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return paging.PageResult[Entry]{}, scope.ErrDenied
	}
	norm, err := (paging.Config{
		DefaultLimit: paging.DefaultLimit,
		MaxLimit:     500,
		MaxOffset:    paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	rootsFlag := "false"
	if rootsOnly {
		rootsFlag = "true"
	}
	binding := paging.NewBinding().
		Add("module", "filemanagement.trash").
		Add("tenant", b.Ref.TenantID).
		Add("scope_kind", b.Ref.Kind).
		Add("scope_id", b.Ref.ID).
		Add("roots_only", rootsFlag).
		Digest()
	var after *TrashCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[TrashCursor](norm.Cursor, binding, nil, paging.DefaultMaxCursorLength)
		if err != nil {
			return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if cur.DeletedBatchAt.IsZero() || strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
			return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		cur.DeletedBatchAt = cur.DeletedBatchAt.UTC()
		after = &cur
	}
	encode := func(last Entry) (string, error) {
		var batchAt time.Time
		if last.DeletedBatchAt != nil {
			batchAt = last.DeletedBatchAt.UTC()
		}
		return paging.EncodeCursor(TrashCursor{DeletedBatchAt: batchAt, ID: last.ID}, binding, nil)
	}
	if ps, ok := s.store.(PagedStore); ok {
		fetched, total, err := ps.ListTrashPage(ctx, TrashPageQuery{
			RootsOnly: rootsOnly,
			Limit:     norm.FetchLimit(),
			Offset:    norm.Offset,
			After:     after,
		})
		if err != nil {
			return paging.PageResult[Entry]{}, err
		}
		return paging.BuildPage(fetched, total, norm, encode)
	}
	all, err := s.store.ListTrash(ctx, rootsOnly)
	if err != nil {
		return paging.PageResult[Entry]{}, err
	}
	var afterFn func(Entry) bool
	if after != nil {
		afterFn = func(e Entry) bool {
			if e.DeletedBatchAt == nil {
				return false
			}
			t := e.DeletedBatchAt.UTC()
			if !t.Equal(after.DeletedBatchAt) {
				return t.Before(after.DeletedBatchAt)
			}
			return e.ID > after.ID
		}
	}
	return paging.SlicePage(all, norm, afterFn, encode)
}

func (s *Service) RestoreBatch(ctx context.Context, batchAt time.Time) (int64, error) {
	var n int64
	err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var rErr error
		n, rErr = s.store.RestoreBatch(txCtx, batchAt, s.now())
		return rErr
	})
	return n, err
}

func (s *Service) Open(ctx context.Context, id string) (Entry, io.ReadCloser, error) {
	entry, found, err := s.store.GetEntry(ctx, id)
	if err != nil {
		return Entry{}, nil, err
	}
	if !found || entry.State != StateReady || entry.DeletedAt != nil || entry.Kind != KindFile {
		return Entry{}, nil, ErrNotFound
	}
	rc, err := s.blobs.Get(ctx, entry.StorageKey)
	if err != nil {
		return Entry{}, nil, err
	}
	return entry, rc, nil
}

// ListVisibleChildren returns children of parentID filtered by VisibilityFilter.
// If any ancestor directory up to root is missing, deleted, or invisible, nil is returned.
func (s *Service) ListVisibleChildren(ctx context.Context, parentID string) ([]Entry, error) {
	parentID = strings.TrimSpace(parentID)
	if s.visibility != nil && parentID != "" {
		cur := parentID
		seen := map[string]bool{}
		for cur != "" {
			if seen[cur] {
				return nil, nil
			}
			seen[cur] = true
			anc, found, err := s.store.GetEntry(ctx, cur)
			if err != nil {
				return nil, err
			}
			if !found || anc.DeletedAt != nil || !s.visibility(ctx, anc) {
				return nil, nil
			}
			cur = anc.ParentID
		}
	}
	children, err := s.store.ListChildren(ctx, parentID)
	if err != nil || s.visibility == nil {
		return children, err
	}
	out := make([]Entry, 0, len(children))
	for _, ch := range children {
		if s.visibility(ctx, ch) {
			out = append(out, ch)
		}
	}
	return out, nil
}

// ListVisibleChildrenPage returns a bounded page of visible children under
// parentID ordered by (kind DESC, normalized_name ASC, id ASC). When a
// VisibilityFilter is installed, it scans bounded SQL batches via PagedStore
// so invisible entries never leak into Items or Total.
func (s *Service) ListVisibleChildrenPage(ctx context.Context, parentID string, req paging.PageRequest) (paging.PageResult[Entry], error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return paging.PageResult[Entry]{}, scope.ErrDenied
	}
	parentID = strings.TrimSpace(parentID)
	norm, err := (paging.Config{
		MaxCursorLength: childrenCursorLimit,
		DefaultLimit:    paging.DefaultLimit,
		MaxLimit:        500,
		MaxOffset:       paging.DefaultMaxOffset,
	}).Normalize(req)
	if err != nil {
		return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	binding := paging.NewBinding().
		Add("module", "filemanagement.children").
		Add("tenant", b.Ref.TenantID).
		Add("scope_kind", b.Ref.Kind).
		Add("scope_id", b.Ref.ID).
		Add("parent_id", parentID).
		Digest()
	var after *EntryCursor
	if norm.UsingCursor() {
		cur, err := paging.DecodeCursor[EntryCursor](norm.Cursor, binding, nil, childrenCursorLimit)
		if err != nil {
			return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if cur.Kind == "" || strings.TrimSpace(cur.ID) == "" || strings.TrimSpace(cur.ID) != cur.ID {
			return paging.PageResult[Entry]{}, fmt.Errorf("%w: %w", ErrInvalid, paging.ErrCursorInvalid)
		}
		after = &cur
	}
	encode := func(last Entry) (string, error) {
		return paging.EncodeCursor(EntryCursor{
			Kind:           last.Kind,
			NormalizedName: last.NormalizedName,
			ID:             last.ID,
		}, binding, nil)
	}
	if s.visibility != nil && parentID != "" {
		cur := parentID
		seen := map[string]bool{}
		for cur != "" {
			if seen[cur] {
				return paging.BuildPage([]Entry{}, 0, norm, encode)
			}
			seen[cur] = true
			anc, found, err := s.store.GetEntry(ctx, cur)
			if err != nil {
				return paging.PageResult[Entry]{}, err
			}
			if !found || anc.DeletedAt != nil || !s.visibility(ctx, anc) {
				return paging.BuildPage([]Entry{}, 0, norm, encode)
			}
			cur = anc.ParentID
		}
	}
	afterEntry := func(e Entry) bool {
		if after == nil {
			return true
		}
		if e.Kind != after.Kind {
			return e.Kind < after.Kind
		}
		if e.NormalizedName != after.NormalizedName {
			return e.NormalizedName > after.NormalizedName
		}
		return e.ID > after.ID
	}
	if ps, ok := s.store.(PagedStore); ok {
		if s.visibility == nil {
			fetched, total, err := ps.ListChildrenPage(ctx, ChildrenPageQuery{
				ParentID: parentID,
				Limit:    norm.FetchLimit(),
				Offset:   norm.Offset,
				After:    after,
			})
			if err != nil {
				return paging.PageResult[Entry]{}, err
			}
			return paging.BuildPage(fetched, total, norm, encode)
		}
		// Bounded batch scan prevents loading an entire directory into memory
		// while ensuring invisible entries never leak into Items or Total.
		const batchSize = 200
		var scanAfter *EntryCursor
		var total int64
		var skipped int
		pageBuf := make([]Entry, 0, norm.FetchLimit())
		for {
			batch, _, err := ps.ListChildrenPage(ctx, ChildrenPageQuery{
				ParentID: parentID,
				Limit:    batchSize,
				After:    scanAfter,
			})
			if err != nil {
				return paging.PageResult[Entry]{}, err
			}
			for _, ch := range batch {
				if !s.visibility(ctx, ch) {
					continue
				}
				total++
				if after != nil {
					if !afterEntry(ch) {
						continue
					}
				} else if skipped < norm.Offset {
					skipped++
					continue
				}
				if len(pageBuf) < norm.FetchLimit() {
					pageBuf = append(pageBuf, ch)
				}
			}
			if len(batch) < batchSize {
				break
			}
			last := batch[len(batch)-1]
			scanAfter = &EntryCursor{Kind: last.Kind, NormalizedName: last.NormalizedName, ID: last.ID}
		}
		return paging.BuildPage(pageBuf, total, norm, encode)
	}
	all, err := s.ListVisibleChildren(ctx, parentID)
	if err != nil {
		return paging.PageResult[Entry]{}, err
	}
	return paging.SlicePage(all, norm, afterEntry, encode)
}

// RunCleanup reclaims expired upload reservations and purges trashed entries
// older than trashRetention inside a short UOW, then deletes purged physical
// blobs outside the transaction.
func (s *Service) RunCleanup(ctx context.Context, trashRetention time.Duration) (CleanupReport, error) {
	if ctx == nil || trashRetention < 0 {
		return CleanupReport{}, ErrInvalid
	}
	if err := uow.Check(ctx, false); err == nil {
		return CleanupReport{}, ErrTxForbidden
	}
	cs, ok := s.store.(CleanupStore)
	if !ok {
		return CleanupReport{}, ErrInvalid
	}
	now := s.now()
	cutoff := now.Add(-trashRetention)
	var (
		rep  CleanupReport
		keys []string
	)
	if err := s.uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		released, err := cs.ReclaimExpiredReservations(txCtx, now)
		if err != nil {
			return err
		}
		purgedKeys, purgedCount, err := cs.PurgeExpiredTrash(txCtx, cutoff)
		if err != nil {
			return err
		}
		rep.ReservationsReleased = released
		rep.TrashPurged = purgedCount
		keys = purgedKeys
		return nil
	}); err != nil {
		return CleanupReport{}, err
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if err := s.blobs.Delete(ctx, key); err == nil {
			rep.BlobsDeleted++
		}
	}
	return rep, nil
}
