// Package tenantmanagement implements Host-only tenant lifecycle management
// with immutable IDs, non-UUID renameable names, soft-delete name reservation
// (preventing subdomain/link hijacking), negative caching, post-commit active
// cache invalidation, keyring-encrypted per-tenant DSNs, and Outbox events.
package tenantmanagement

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

const (
	PurposeTenantDSN = "tenantmanagement.dsn"
	MaxNameLength    = 128

	StateActive    = "active"
	StateSuspended = "suspended"
	StateDeleted   = "deleted"
)

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var (
	ErrHostOnly = tmErr{code: "HOST_ONLY", status: http.StatusForbidden}
	ErrInvalid  = tmErr{code: "TENANT_INVALID", status: http.StatusBadRequest}
	ErrNotFound = tmErr{code: "TENANT_NOT_FOUND", status: http.StatusNotFound}
	ErrConflict = tmErr{code: "TENANT_CONFLICT", status: http.StatusConflict}
)

type tmErr struct {
	code   string
	status int
}

func (e tmErr) Error() string   { return e.code }
func (e tmErr) Code() string    { return e.code }
func (e tmErr) HTTPStatus() int { return e.status }

// HostChecker confirms whether ctx belongs to the Host control plane.
type HostChecker func(ctx context.Context) bool

// ProvisionEventPublisher writes a secret-free provisioning event to Outbox in the same UOW.
type ProvisionEventPublisher interface {
	PublishProvisionEvent(ctx context.Context, action, tenantID string, dsnVersion int64) error
}

// Tenant is the Host control-plane tenant master record.
type Tenant struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	NormalizedName string                 `json:"normalized_name"`
	State          string                 `json:"state"`
	DSNCiphertext  string                 `json:"-"`
	DSNVersion     int64                  `json:"dsn_version"`
	Extra          domain.ExtraProperties `json:"extra_properties,omitzero"`
	Version        int64                  `json:"version"`
	DeletedAt      *time.Time             `json:"deleted_at,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

// NormalizeName validates non-empty, bounded length, and rejects UUID-shaped names
// so FindByIDOrName can never confuse a tenant Name with another tenant's ID.
func NormalizeName(name string) (string, error) {
	t := strings.TrimSpace(name)
	if t == "" || len(t) > MaxNameLength || strings.ContainsAny(t, "\r\n\x00") {
		return "", ErrInvalid
	}
	if uuidPattern.MatchString(t) {
		return "", ErrInvalid
	}
	return strings.ToLower(t), nil
}

// Store persists Host tenant records.
type Store interface {
	Insert(ctx context.Context, t Tenant) error
	GetByID(ctx context.Context, id string) (Tenant, bool, error)
	GetByNormalizedName(ctx context.Context, norm string) (Tenant, bool, error)
	UpdateName(ctx context.Context, id, newName, normName string, expectedVersion int64, updatedAt time.Time) error
	UpdateState(ctx context.Context, id, state string, deletedAt *time.Time, expectedVersion int64, updatedAt time.Time) error
	UpdateDSN(ctx context.Context, id, dsnCiphertext string, expectedVersion int64, updatedAt time.Time) (int64, error)
}

type cacheEntry struct {
	tenant    Tenant
	found     bool
	expiresAt time.Time
}

// Service manages Host-only tenant lifecycle with negative caching and post-commit invalidation.
type Service struct {
	store     Store
	isHost    HostChecker
	ring      keyring.KeyRing
	publisher ProvisionEventPublisher
	clock     clock.Clock
	negTTL    time.Duration
	posTTL    time.Duration

	mu     sync.RWMutex
	byID   map[string]cacheEntry
	byName map[string]cacheEntry
}

type Option func(*Service)

func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
		}
	}
}

func WithKeyRing(r keyring.KeyRing) Option {
	return func(s *Service) { s.ring = r }
}

func WithProvisionPublisher(p ProvisionEventPublisher) Option {
	return func(s *Service) { s.publisher = p }
}

func WithCacheTTLs(positive, negative time.Duration) Option {
	return func(s *Service) {
		if positive > 0 {
			s.posTTL = positive
		}
		if negative > 0 {
			s.negTTL = negative
		}
	}
}

func NewService(store Store, isHost HostChecker, opts ...Option) (*Service, error) {
	if store == nil || isHost == nil {
		return nil, ErrInvalid
	}
	s := &Service{
		store:  store,
		isHost: isHost,
		posTTL: 5 * time.Minute,
		negTTL: 30 * time.Second,
		byID:   map[string]cacheEntry{},
		byName: map[string]cacheEntry{},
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

func (s *Service) requireHost(ctx context.Context) error {
	if ctx == nil || !s.isHost(ctx) {
		return ErrHostOnly
	}
	return nil
}

// IsHost reports whether ctx belongs to the Host control plane.
func (s *Service) IsHost(ctx context.Context) bool {
	return s.requireHost(ctx) == nil
}

func (s *Service) invalidate(id string, names ...string) {
	s.mu.Lock()
	if id != "" {
		delete(s.byID, id)
	}
	for _, n := range names {
		if n != "" {
			delete(s.byName, strings.ToLower(strings.TrimSpace(n)))
		}
	}
	s.mu.Unlock()
}

func (s *Service) encryptDSN(ctx context.Context, tenantID, dsn string) (string, error) {
	if strings.TrimSpace(dsn) == "" {
		return "", nil
	}
	if s.ring == nil {
		return "", ErrInvalid
	}
	key, err := s.ring.Active(ctx, PurposeTenantDSN)
	if err != nil {
		return "", err
	}
	rawKey, err := key.SymmetricKey()
	if err != nil {
		return "", err
	}
	defer clear(rawKey)
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	var aad []byte
	for _, p := range []string{"pangolin-tenant-dsn-v1", tenantID} {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(p)))
		aad = append(aad, l[:]...)
		aad = append(aad, p...)
	}
	sealed := aead.Seal(nonce, nonce, []byte(dsn), aad)
	return "tdsn:v1:" + key.ID + ":" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Create inserts a new Host tenant, encrypts any dedicated DSN, writes a
// secret-free provisioning event, and invalidates negative caches after commit.
func (s *Service) Create(ctx context.Context, id, name, dedicatedDSN string, extra domain.ExtraProperties) (Tenant, error) {
	if err := s.requireHost(ctx); err != nil {
		return Tenant{}, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return Tenant{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" || len(id) > MaxNameLength {
		return Tenant{}, ErrInvalid
	}
	norm, err := NormalizeName(name)
	if err != nil {
		return Tenant{}, err
	}
	ct, err := s.encryptDSN(ctx, id, dedicatedDSN)
	if err != nil {
		return Tenant{}, err
	}
	var dsnVer int64
	if ct != "" {
		dsnVer = 1
	}
	now := s.now()
	t := Tenant{
		ID:             id,
		Name:           strings.TrimSpace(name),
		NormalizedName: norm,
		State:          StateActive,
		DSNCiphertext:  ct,
		DSNVersion:     dsnVer,
		Extra:          extra.Clone(),
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.Insert(ctx, t); err != nil {
		return Tenant{}, err
	}
	if s.publisher != nil {
		if err := s.publisher.PublishProvisionEvent(ctx, "tenant.created", t.ID, t.DSNVersion); err != nil {
			return Tenant{}, err
		}
	}
	if err := uow.OnCompleted(ctx, func(context.Context, uow.Completion) error {
		s.invalidate(t.ID, t.NormalizedName)
		return nil
	}); err != nil {
		return Tenant{}, err
	}
	return t, nil
}

// Rename changes a tenant's display/routing name and invalidates both old and new cache entries after commit.
func (s *Service) Rename(ctx context.Context, id, newName string, expectedVersion int64) error {
	if err := s.requireHost(ctx); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	norm, err := NormalizeName(newName)
	if err != nil {
		return err
	}
	cur, found, err := s.store.GetByID(ctx, id)
	if err != nil || !found {
		return ErrNotFound
	}
	if cur.State == StateDeleted {
		return ErrConflict
	}
	if err := s.store.UpdateName(ctx, id, strings.TrimSpace(newName), norm, expectedVersion, s.now()); err != nil {
		return err
	}
	if err := uow.OnCompleted(ctx, func(context.Context, uow.Completion) error {
		s.invalidate(id, cur.NormalizedName, norm)
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// Suspend immediately marks a tenant suspended and clears cache after commit.
func (s *Service) Suspend(ctx context.Context, id string, expectedVersion int64) error {
	return s.setState(ctx, id, StateSuspended, nil, expectedVersion)
}

// SoftDelete marks a tenant deleted WITHOUT releasing normalized_name (anti-hijack).
func (s *Service) SoftDelete(ctx context.Context, id string, expectedVersion int64) error {
	now := s.now()
	return s.setState(ctx, id, StateDeleted, &now, expectedVersion)
}

func (s *Service) setState(ctx context.Context, id, state string, deletedAt *time.Time, expectedVersion int64) error {
	if err := s.requireHost(ctx); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	cur, found, err := s.store.GetByID(ctx, id)
	if err != nil || !found {
		return ErrNotFound
	}
	if err := s.store.UpdateState(ctx, id, state, deletedAt, expectedVersion, s.now()); err != nil {
		return err
	}
	if err := uow.OnCompleted(ctx, func(context.Context, uow.Completion) error {
		s.invalidate(id, cur.NormalizedName)
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// RotateDSN encrypts a new dedicated DSN, bumps dsn_version, and emits a secret-free event.
func (s *Service) RotateDSN(ctx context.Context, id, newDSN string, expectedVersion int64) (int64, error) {
	if err := s.requireHost(ctx); err != nil {
		return 0, err
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ct, err := s.encryptDSN(ctx, id, newDSN)
	if err != nil {
		return 0, err
	}
	ver, err := s.store.UpdateDSN(ctx, id, ct, expectedVersion, s.now())
	if err != nil {
		return 0, err
	}
	if s.publisher != nil {
		if err := s.publisher.PublishProvisionEvent(ctx, "tenant.dsn_updated", id, ver); err != nil {
			return 0, err
		}
	}
	cur, found, _ := s.store.GetByID(ctx, id)
	if found {
		if err := uow.OnCompleted(ctx, func(context.Context, uow.Completion) error {
			s.invalidate(id, cur.NormalizedName)
			return nil
		}); err != nil {
			return 0, err
		}
	}
	return ver, nil
}

// FindByIDOrName resolves a tenant using positive and bounded negative caching.
// Oversized or invalid names are rejected without polluting the negative cache.
func (s *Service) FindByIDOrName(ctx context.Context, idOrName string) (Tenant, bool, error) {
	trimmed := strings.TrimSpace(idOrName)
	if trimmed == "" || len(trimmed) > MaxNameLength {
		return Tenant{}, false, ErrInvalid
	}
	now := s.now()
	isUUID := uuidPattern.MatchString(trimmed)
	key := strings.ToLower(trimmed)
	s.mu.RLock()
	var ce cacheEntry
	var hit bool
	if isUUID {
		ce, hit = s.byID[trimmed]
	} else {
		ce, hit = s.byName[key]
		if !hit {
			ce, hit = s.byID[trimmed]
		}
	}
	s.mu.RUnlock()
	if hit && now.Before(ce.expiresAt) {
		return ce.tenant, ce.found, nil
	}

	var t Tenant
	var found bool
	var err error
	if isUUID {
		t, found, err = s.store.GetByID(ctx, trimmed)
	} else {
		t, found, err = s.store.GetByID(ctx, trimmed)
		if err == nil && !found {
			t, found, err = s.store.GetByNormalizedName(ctx, key)
		}
	}
	if err != nil {
		return Tenant{}, false, err
	}
	ttl := s.negTTL
	if found {
		ttl = s.posTTL
	}
	entry := cacheEntry{tenant: t, found: found, expiresAt: now.Add(ttl)}
	s.mu.Lock()
	if isUUID {
		s.byID[trimmed] = entry
	} else {
		s.byName[key] = entry
		if found {
			s.byID[t.ID] = entry
		}
	}
	s.mu.Unlock()
	if found && t.State != StateActive {
		return t, true, nil
	}
	return t, found, nil
}

// CheckActive fails closed when a tenant is missing, suspended, or deleted.
func (s *Service) CheckActive(ctx context.Context, idOrName string) (Tenant, error) {
	t, found, err := s.FindByIDOrName(ctx, idOrName)
	if err != nil {
		return Tenant{}, err
	}
	if !found {
		return Tenant{}, ErrNotFound
	}
	if t.State != StateActive {
		return Tenant{}, errors.Join(ErrHostOnly, errors.New("TENANT_INACTIVE"))
	}
	return t, nil
}
