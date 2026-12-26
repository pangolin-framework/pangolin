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
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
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

// cachedTenant explicitly serializes DSNCiphertext (ciphertext ONLY; never
// plaintext DSN) while Tenant.DSNCiphertext remains json:"-" for public APIs.
type cachedTenant struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	NormalizedName string                 `json:"normalized_name"`
	State          string                 `json:"state"`
	DSNCiphertext  string                 `json:"dsn_ciphertext,omitempty"`
	DSNVersion     int64                  `json:"dsn_version"`
	Extra          domain.ExtraProperties `json:"extra_properties,omitzero"`
	Version        int64                  `json:"version"`
	DeletedAt      *time.Time             `json:"deleted_at,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

func toCachedTenant(t Tenant) cachedTenant {
	return cachedTenant{
		ID:             t.ID,
		Name:           t.Name,
		NormalizedName: t.NormalizedName,
		State:          t.State,
		DSNCiphertext:  t.DSNCiphertext,
		DSNVersion:     t.DSNVersion,
		Extra:          t.Extra.Clone(),
		Version:        t.Version,
		DeletedAt:      t.DeletedAt,
		CreatedAt:      t.CreatedAt,
		UpdatedAt:      t.UpdatedAt,
	}
}

func (c cachedTenant) toTenant() Tenant {
	return Tenant{
		ID:             c.ID,
		Name:           c.Name,
		NormalizedName: c.NormalizedName,
		State:          c.State,
		DSNCiphertext:  c.DSNCiphertext,
		DSNVersion:     c.DSNVersion,
		Extra:          c.Extra.Clone(),
		Version:        c.Version,
		DeletedAt:      c.DeletedAt,
		CreatedAt:      c.CreatedAt,
		UpdatedAt:      c.UpdatedAt,
	}
}

type cacheEntry struct {
	Found  bool         `json:"f"`
	Tenant cachedTenant `json:"t"`
}

// Service manages Host-only tenant lifecycle with negative caching and post-commit invalidation.
type Service struct {
	store     Store
	isHost    HostChecker
	ring      keyring.KeyRing
	publisher ProvisionEventPublisher
	clock     clock.Clock
	negTTL           time.Duration
	posTTL           time.Duration
	explicitEpochTTL time.Duration
	cacheCapacity    int
	optErr           error
	cache            kcache.Store
	typed            *kcache.Typed[cacheEntry]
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

// WithCacheEpochTTL overrides the TTL for tenant version-stamp epoch keys
// (default max(posTTL*4, 5m)).
func WithCacheEpochTTL(d time.Duration) Option {
	return func(s *Service) {
		if d <= 0 {
			s.optErr = ErrInvalid
			return
		}
		s.explicitEpochTTL = d
	}
}

// WithCacheCapacity overrides the capacity of the default single-node memory
// cache used when WithCache is omitted (default 4096).
func WithCacheCapacity(capacity int) Option {
	return func(s *Service) {
		if capacity < 1 {
			s.optErr = ErrInvalid
			return
		}
		s.cacheCapacity = capacity
	}
}

// WithCache replaces the default single-node bounded memory cache with a
// shared kernel/cache.Store (e.g. Redis) for immediate multi-node tenant
// suspension, rename, and soft-delete synchronization.
func WithCache(store kcache.Store) Option {
	return func(s *Service) {
		s.cache = kcache.Effective(store)
	}
}

func NewService(store Store, isHost HostChecker, opts ...Option) (*Service, error) {
	if store == nil || isHost == nil {
		return nil, ErrInvalid
	}
	s := &Service{
		store:         store,
		isHost:        isHost,
		posTTL:        5 * time.Minute,
		negTTL:        30 * time.Second,
		cacheCapacity: 4096,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.optErr != nil {
		return nil, s.optErr
	}
	s.clock = clock.Effective(s.clock)
	if s.cache == nil {
		// Backward-compatible single-node default preserving existing positive/negative
		// cache tests when WithCache is omitted.
		mem, err := kcache.NewMemory(s.cacheCapacity, s.clock)
		if err != nil {
			return nil, err
		}
		s.cache = mem
	}
	typed, err := kcache.NewTyped[cacheEntry](s.cache)
	if err != nil {
		return nil, err
	}
	s.typed = typed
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

func tenantIDVerKey(id string) (kcache.Key, error) {
	return kcache.HostKey("tenantmgmt", "idver", id)
}

func tenantNameVerKey(norm string) (kcache.Key, error) {
	return kcache.HostKey("tenantmgmt", "namever", norm)
}

func (s *Service) epochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(s.posTTL, s.explicitEpochTTL)
}

func (s *Service) invalidateKeys(ctx context.Context, id string, names ...string) error {
	var keys []kcache.Key
	if id != "" {
		if k, err := tenantIDVerKey(id); err == nil {
			keys = append(keys, k)
		}
	}
	for _, n := range names {
		norm := strings.ToLower(strings.TrimSpace(n))
		if norm != "" {
			if k, err := tenantNameVerKey(norm); err == nil {
				keys = append(keys, k)
			}
		}
	}
	return uow.CacheInvalidateAfterCommit(ctx, s.cache, keys...)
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
	if err := s.invalidateKeys(ctx, t.ID, t.NormalizedName); err != nil {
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
	if err := s.invalidateKeys(ctx, id, cur.NormalizedName, norm); err != nil {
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
	if err := s.invalidateKeys(ctx, id, cur.NormalizedName); err != nil {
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
		if err := s.invalidateKeys(ctx, id, cur.NormalizedName); err != nil {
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
	isUUID := uuidPattern.MatchString(trimmed)
	key := strings.ToLower(trimmed)
	cacheActive := kcache.BackendOf(s.cache) != "nop" && !uow.InWriteTransaction(ctx)
	var (
		idVer   string
		nameVer string
	)
	if cacheActive {
		epochTTL := s.epochTTL()
		if isUUID {
			if vk, err := tenantIDVerKey(trimmed); err == nil {
				if v, verr := kcache.LoadEpoch(ctx, s.cache, vk, epochTTL); verr == nil && v != "" {
					idVer = v
					if dk, derr := kcache.HostKey("tenantmgmt", "id", trimmed, idVer); derr == nil {
						if ce, hit, gerr := s.typed.Get(ctx, dk); gerr == nil && hit {
							return ce.Tenant.toTenant(), ce.Found, nil
						} else if gerr != nil {
							slog.WarnContext(ctx, "tenantmanagement cache read degraded", "error", gerr)
						}
					}
				} else if verr != nil {
					slog.WarnContext(ctx, "tenantmanagement epoch lookup degraded", "error", verr)
				}
			}
		} else {
			if nvk, err := tenantNameVerKey(key); err == nil {
				if v, verr := kcache.LoadEpoch(ctx, s.cache, nvk, epochTTL); verr == nil && v != "" {
					nameVer = v
					if nk, derr := kcache.HostKey("tenantmgmt", "name", key, nameVer); derr == nil {
						if ce, hit, gerr := s.typed.Get(ctx, nk); gerr == nil && hit {
							return ce.Tenant.toTenant(), ce.Found, nil
						} else if gerr != nil {
							slog.WarnContext(ctx, "tenantmanagement cache read degraded", "error", gerr)
						}
					}
				} else if verr != nil {
					slog.WarnContext(ctx, "tenantmanagement epoch lookup degraded", "error", verr)
				}
			}
			if ivk, err := tenantIDVerKey(trimmed); err == nil {
				if v, verr := kcache.LoadEpoch(ctx, s.cache, ivk, epochTTL); verr == nil && v != "" {
					idVer = v
					if ik, derr := kcache.HostKey("tenantmgmt", "id", trimmed, idVer); derr == nil {
						if ce, hit, gerr := s.typed.Get(ctx, ik); gerr == nil && hit {
							return ce.Tenant.toTenant(), ce.Found, nil
						}
					}
				}
			}
		}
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
	if cacheActive {
		ttl := s.negTTL
		if found {
			ttl = s.posTTL
		}
		entry := cacheEntry{Found: found, Tenant: toCachedTenant(t)}
		if isUUID {
			if idVer != "" {
				if dk, kerr := kcache.HostKey("tenantmgmt", "id", trimmed, idVer); kerr == nil {
					if serr := s.typed.Set(ctx, dk, entry, ttl); serr != nil {
						slog.WarnContext(ctx, "tenantmanagement cache write skipped", "error", serr)
					}
				}
			}
		} else {
			if nameVer != "" {
				if nk, kerr := kcache.HostKey("tenantmgmt", "name", key, nameVer); kerr == nil {
					_ = s.typed.Set(ctx, nk, entry, ttl)
				}
			}
			if found && t.ID == trimmed && idVer != "" {
				if ik, kerr := kcache.HostKey("tenantmgmt", "id", t.ID, idVer); kerr == nil {
					_ = s.typed.Set(ctx, ik, entry, ttl)
				}
			}
		}
	}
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
