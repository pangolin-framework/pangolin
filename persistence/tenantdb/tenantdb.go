// Package tenantdb implements hybrid per-tenant dedicated database routing
// with security/keyring envelope-encrypted DSNs, bounded LRU/IdleTTL PoolCache
// that never closes pools with active transactions, uow.ResourceResolver
// integration, and DSN-deduplicated MigrateAll / SeedAll operations.
package tenantdb

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const PurposeDSNEncryption = "tenantdb.dsn"

// State represents the operational status of a dedicated tenant database.
type State string

const (
	StateActive   State = "active"
	StateDisabled State = "disabled"
)

var (
	ErrInvalid        = tdbErr{code: "TENANTDB_INVALID", status: http.StatusBadRequest}
	ErrNotFound       = tdbErr{code: "TENANTDB_NOT_FOUND", status: http.StatusNotFound}
	ErrTenantDisabled = tdbErr{code: "TENANTDB_DISABLED", status: http.StatusForbidden}
)

type tdbErr struct {
	code   string
	status int
}

func (e tdbErr) Error() string   { return e.code }
func (e tdbErr) Code() string    { return e.code }
func (e tdbErr) HTTPStatus() int { return e.status }

// Record is one persisted dedicated tenant database entry storing only the
// envelope-encrypted DSN.
type Record struct {
	TenantID     string        `json:"tenant_id"`
	Driver       dbport.Engine `json:"driver"`
	EncryptedDSN string        `json:"-"` // never serialized into API responses/logs
	State        State         `json:"state"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

// Store is the persistence contract implemented by persistence/tenantdb/database.
type Store interface {
	Upsert(ctx context.Context, rec Record) error
	Get(ctx context.Context, tenantID string) (Record, bool, error)
	Delete(ctx context.Context, tenantID string) error
	List(ctx context.Context) ([]Record, error)
}

// Opener opens a concrete database.Resource and its close hook for (driver, dsn).
type Opener func(ctx context.Context, driver dbport.Engine, dsn string) (res dbport.Resource, closeFn func() error, err error)

type poolEntry struct {
	key      string
	encHash  string
	driver   dbport.Engine
	dsn      string
	res      dbport.Resource
	closeFn  func() error
	elem     *list.Element
	activeTx int64
	lastUsed time.Time
	evicted  bool
	closed   bool
}

type inflightOpen struct {
	done           chan struct{}
	epoch          uint64
	callerCanceled bool
	err            error
}

// PoolCache is a bounded LRU + IdleTTL cache of per-tenant database pools.
// Evicted pools with active transactions are closed automatically once their
// last active transaction finishes (never mid-transaction).
type PoolCache struct {
	maxPools int
	idleTTL  time.Duration
	opener   Opener
	clock    clock.Clock

	mu        sync.Mutex
	closed    bool
	epoch     map[string]uint64
	entries   map[string]*poolEntry
	byEncHash map[string]*poolEntry
	inflight  map[string]*inflightOpen
	lru       *list.List
}

func (c *PoolCache) now() time.Time { return clock.Effective(c.clock).Now().UTC() }

// CacheConfig configures PoolCache bounds.
type CacheConfig struct {
	MaxPools int
	IdleTTL  time.Duration
	Opener   Opener
	Clock    clock.Clock
}

// NewPoolCache creates a bounded PoolCache.
func NewPoolCache(cfg CacheConfig) (*PoolCache, error) {
	if cfg.Opener == nil {
		return nil, fmt.Errorf("%w: opener required", ErrInvalid)
	}
	if cfg.MaxPools <= 0 {
		cfg.MaxPools = 64
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 15 * time.Minute
	}
	return &PoolCache{
		maxPools: cfg.MaxPools,
		idleTTL:  cfg.IdleTTL,
		opener:   cfg.Opener,
		clock:    clock.Effective(cfg.Clock),
		epoch:     make(map[string]uint64),
		entries:   make(map[string]*poolEntry),
		byEncHash: make(map[string]*poolEntry),
		inflight:  make(map[string]*inflightOpen),
		lru:       list.New(),
	}, nil
}

// PoolHandle represents one checked-out pool reference that protects the pool
// from premature closing while a UOW transaction is active.
type PoolHandle struct {
	cache *PoolCache
	entry *poolEntry
	once  sync.Once
}

// Resource returns the underlying database.Resource.
func (h *PoolHandle) Resource() dbport.Resource { return h.entry.res }

// Release decrements the active transaction count and closes the pool if it
// was already evicted.
func (h *PoolHandle) Release() {
	h.once.Do(func() {
		h.cache.releaseEntry(h.entry)
	})
}

func poolCacheKey(tenantID string, driver dbport.Engine, dsn string) string {
	return tenantID + "\x00" + string(driver) + "\x00" + dsn
}

func poolEncHashKey(tenantID string, driver dbport.Engine, encHash string) string {
	return tenantID + "\x00" + string(driver) + "\x00" + encHash
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// acquireWithEncryptedDSN checks byEncHash first so warm pools skip both
// encryptor.Decrypt and KeyRing DB reads entirely.
func (c *PoolCache) acquireWithEncryptedDSN(
	ctx context.Context,
	tenantID string,
	driver dbport.Engine,
	encDSNHash string,
	decrypt func() (string, error),
) (*PoolHandle, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	c.ReapIdle()
	ehk := poolEncHashKey(tenantID, driver, encDSNHash)
	now := c.now().UTC()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: pool cache closed", ErrInvalid)
	}
	if e, ok := c.byEncHash[ehk]; ok && !e.evicted {
		e.activeTx++
		e.lastUsed = now
		c.lru.MoveToFront(e.elem)
		c.mu.Unlock()
		return &PoolHandle{cache: c, entry: e}, nil
	}
	c.mu.Unlock()

	plainDSN, err := decrypt()
	if err != nil {
		return nil, err
	}
	handle, err := c.Acquire(ctx, tenantID, driver, plainDSN)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if !handle.entry.evicted && !c.closed {
		if handle.entry.encHash != "" && handle.entry.encHash != ehk {
			delete(c.byEncHash, handle.entry.encHash)
		}
		handle.entry.encHash = ehk
		c.byEncHash[ehk] = handle.entry
	}
	c.mu.Unlock()
	return handle, nil
}

// Acquire returns a checked-out PoolHandle for (tenantID, driver, dsn),
// opening a new pool if absent (deduplicated per key via in-flight singleflight)
// and evicting idle LRU entries when exceeding MaxPools.
func (c *PoolCache) Acquire(ctx context.Context, tenantID string, driver dbport.Engine, dsn string) (*PoolHandle, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	c.ReapIdle()
	key := poolCacheKey(tenantID, driver, dsn)

	for {
		now := c.now().UTC()
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, fmt.Errorf("%w: pool cache closed", ErrInvalid)
		}
		if e, ok := c.entries[key]; ok {
			e.activeTx++
			e.lastUsed = now
			c.lru.MoveToFront(e.elem)
			c.mu.Unlock()
			return &PoolHandle{cache: c, entry: e}, nil
		}
		curEpoch := c.epoch[tenantID]
		if call, ok := c.inflight[key]; ok && call.epoch == curEpoch {
			c.mu.Unlock()
			select {
			case <-call.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if call.err != nil {
				if call.callerCanceled && ctx.Err() == nil {
					continue
				}
				return nil, call.err
			}
			continue
		}
		if c.inflight == nil {
			c.inflight = make(map[string]*inflightOpen)
		}
		call := &inflightOpen{done: make(chan struct{}), epoch: curEpoch}
		c.inflight[key] = call
		c.mu.Unlock()

		var (
			res     dbport.Resource
			closeFn func() error
			err     error
		)
		completed := false
		func() {
			defer func() {
				if !completed {
					c.mu.Lock()
					if c.inflight[key] == call {
						delete(c.inflight, key)
					}
					call.err = fmt.Errorf("%w: opener panicked", ErrInvalid)
					close(call.done)
					c.mu.Unlock()
				}
			}()
			res, closeFn, err = c.opener(ctx, driver, dsn)
			completed = true
		}()

		if err != nil {
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			call.err = err
			call.callerCanceled = ctx.Err() != nil
			close(call.done)
			c.mu.Unlock()
			return nil, err
		}

		var toClose []func() error
		c.mu.Lock()
		if c.inflight[key] == call {
			delete(c.inflight, key)
		}
		if c.closed {
			closedErr := fmt.Errorf("%w: pool cache closed", ErrInvalid)
			call.err = closedErr
			close(call.done)
			c.mu.Unlock()
			if closeFn != nil {
				_ = closeFn()
			}
			return nil, closedErr
		}
		if c.epoch[tenantID] != call.epoch {
			// Tenant was evicted while opener ran; return an already-evicted handle
			// without inserting into c.entries so it closes immediately upon Release.
			entry := &poolEntry{
				key:      key,
				driver:   driver,
				dsn:      dsn,
				res:      res,
				closeFn:  closeFn,
				activeTx: 1,
				lastUsed: now,
				evicted:  true,
			}
			close(call.done)
			c.mu.Unlock()
			return &PoolHandle{cache: c, entry: entry}, nil
		}
		if existing, ok := c.entries[key]; ok {
			existing.activeTx++
			existing.lastUsed = now
			c.lru.MoveToFront(existing.elem)
			close(call.done)
			c.mu.Unlock()
			if closeFn != nil {
				_ = closeFn()
			}
			return &PoolHandle{cache: c, entry: existing}, nil
		}
		entry := &poolEntry{
			key:      key,
			driver:   driver,
			dsn:      dsn,
			res:      res,
			closeFn:  closeFn,
			activeTx: 1,
			lastUsed: now,
		}
		entry.elem = c.lru.PushFront(entry)
		c.entries[key] = entry

		// Enforce MaxPools via LRU eviction, preferring the oldest idle (activeTx == 0)
		// entry before falling back to an active entry.
		for c.lru.Len() > c.maxPools {
			var victimElem *list.Element
			for elem := c.lru.Back(); elem != nil; elem = elem.Prev() {
				e := elem.Value.(*poolEntry)
				if e == entry {
					continue
				}
				if e.activeTx == 0 {
					victimElem = elem
					break
				}
			}
			if victimElem == nil {
				for elem := c.lru.Back(); elem != nil; elem = elem.Prev() {
					if elem.Value.(*poolEntry) != entry {
						victimElem = elem
						break
					}
				}
			}
			if victimElem == nil {
				break
			}
			victim := victimElem.Value.(*poolEntry)
			c.lru.Remove(victimElem)
			delete(c.entries, victim.key)
			if victim.encHash != "" && c.byEncHash[victim.encHash] == victim {
				delete(c.byEncHash, victim.encHash)
			}
			victim.evicted = true
			if victim.activeTx == 0 && !victim.closed && victim.closeFn != nil {
				victim.closed = true
				toClose = append(toClose, victim.closeFn)
			}
		}
		close(call.done)
		c.mu.Unlock()

		for _, fn := range toClose {
			_ = fn()
		}
		return &PoolHandle{cache: c, entry: entry}, nil
	}
}

func (c *PoolCache) releaseEntry(e *poolEntry) {
	var fn func() error
	c.mu.Lock()
	if e.activeTx > 0 {
		e.activeTx--
	}
	e.lastUsed = c.now().UTC()
	if e.evicted && e.activeTx == 0 && !e.closed && e.closeFn != nil {
		e.closed = true
		fn = e.closeFn
	}
	c.mu.Unlock()
	if fn != nil {
		_ = fn()
	}
}

// EvictTenant removes all cached pools belonging to tenantID. Pools with zero
// active transactions close immediately; active pools close when released.
func (c *PoolCache) EvictTenant(tenantID string) {
	prefix := tenantID + "\x00"
	var toClose []func() error
	c.mu.Lock()
	c.epoch[tenantID]++
	for k := range c.inflight {
		if strings.HasPrefix(k, prefix) {
			delete(c.inflight, k)
		}
	}
	for k, e := range c.entries {
		if strings.HasPrefix(k, prefix) {
			c.lru.Remove(e.elem)
			delete(c.entries, k)
			if e.encHash != "" && c.byEncHash[e.encHash] == e {
				delete(c.byEncHash, e.encHash)
			}
			e.evicted = true
			if e.activeTx == 0 && !e.closed && e.closeFn != nil {
				e.closed = true
				toClose = append(toClose, e.closeFn)
			}
		}
	}
	c.mu.Unlock()
	for _, fn := range toClose {
		_ = fn()
	}
}

// ReapIdle evicts and closes pools idle longer than IdleTTL with zero active transactions.
func (c *PoolCache) ReapIdle() int {
	now := c.now().UTC()
	var toClose []func() error
	c.mu.Lock()
	for elem := c.lru.Back(); elem != nil; {
		prev := elem.Prev()
		e := elem.Value.(*poolEntry)
		if e.activeTx == 0 && now.Sub(e.lastUsed) >= c.idleTTL {
			c.lru.Remove(elem)
			delete(c.entries, e.key)
			if e.encHash != "" && c.byEncHash[e.encHash] == e {
				delete(c.byEncHash, e.encHash)
			}
			e.evicted = true
			if !e.closed && e.closeFn != nil {
				e.closed = true
				toClose = append(toClose, e.closeFn)
			}
		}
		elem = prev
	}
	c.mu.Unlock()
	for _, fn := range toClose {
		_ = fn()
	}
	return len(toClose)
}

// Close marks the cache closed and evicts/closes all idle pools in the cache.
func (c *PoolCache) Close() error {
	var toClose []func() error
	c.mu.Lock()
	c.closed = true
	for k, e := range c.entries {
		c.lru.Remove(e.elem)
		delete(c.entries, k)
		if e.encHash != "" && c.byEncHash[e.encHash] == e {
			delete(c.byEncHash, e.encHash)
		}
		e.evicted = true
		if e.activeTx == 0 && !e.closed && e.closeFn != nil {
			e.closed = true
			toClose = append(toClose, e.closeFn)
		}
	}
	c.mu.Unlock()
	var errs []error
	for _, fn := range toClose {
		if err := fn(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Size returns the current number of cached pools.
func (c *PoolCache) Size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// leasedResource wraps one checked-out PoolHandle so Begin/Commit/Rollback/Release
// hold the pool alive for the exact lifetime of the UOW transaction.
type leasedResource struct {
	handle *PoolHandle
	once   sync.Once
}

func (r *leasedResource) DatabaseKey() string       { return r.handle.Resource().DatabaseKey() }
func (r *leasedResource) RequiresTransaction() bool { return r.handle.Resource().RequiresTransaction() }
func (r *leasedResource) Release() {
	if r == nil || r.handle == nil {
		return
	}
	r.once.Do(func() {
		r.handle.Release()
	})
}
func (r *leasedResource) Begin(ctx context.Context, opts uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	work, tx, err := r.handle.Resource().Begin(ctx, opts)
	if err != nil {
		if tx != nil {
			if opts.Transactional {
				_ = tx.Rollback(ctx)
			} else if rel, ok := tx.(interface{ Release(context.Context) error }); ok {
				_ = rel.Release(ctx)
			}
		}
		r.Release()
		return nil, nil, err
	}
	if work == nil || tx == nil {
		r.Release()
		return work, tx, nil
	}
	return work, &leasedTx{inner: tx, handle: r.handle}, nil
}

type leasedTx struct {
	inner  uow.Transaction
	handle *PoolHandle
}

func (t *leasedTx) Commit(ctx context.Context) error {
	return t.inner.Commit(ctx)
}
func (t *leasedTx) Rollback(ctx context.Context) error {
	defer t.handle.Release()
	return t.inner.Rollback(ctx)
}
func (t *leasedTx) Release(ctx context.Context) error {
	defer t.handle.Release()
	if rel, ok := t.inner.(interface{ Release(context.Context) error }); ok {
		return rel.Release(ctx)
	}
	return nil
}
func (t *leasedTx) Flush(ctx context.Context) error {
	if f, ok := t.inner.(interface{ Flush(context.Context) error }); ok {
		return f.Flush(ctx)
	}
	return nil
}
func (t *leasedTx) BeforeCommit(ctx context.Context) error {
	if f, ok := t.inner.(interface{ BeforeCommit(context.Context) error }); ok {
		return f.BeforeCommit(ctx)
	}
	return nil
}
func (t *leasedTx) Prepare(ctx context.Context) error {
	if f, ok := t.inner.(interface{ Prepare(context.Context) error }); ok {
		return f.Prepare(ctx)
	}
	return nil
}
func (t *leasedTx) CommitFailureOutcome(err error) uow.Outcome {
	if f, ok := t.inner.(interface{ CommitFailureOutcome(error) uow.Outcome }); ok {
		return f.CommitFailureOutcome(err)
	}
	return uow.Unknown
}

// RouterConfig configures TenantResourceRouter.
type RouterConfig struct {
	DefaultResource dbport.Resource
	DefaultDriver   dbport.Engine
	DefaultDSN      string
	Store           Store
	Encryptor       keyring.EnvelopeEncryptor
	Cache           *PoolCache
	Clock           clock.Clock
	// RequireDedicated disables silent fallback to DefaultResource when a
	// non-host tenant has no dedicated routing record, failing closed with
	// ErrNotFound instead.
	RequireDedicated bool
	// RouteCache optionally caches encrypted routing metadata (EncryptedDSN
	// ciphertext ONLY, never plaintext DSN) and negative shared-DB lookups.
	RouteCache kcache.Store
	// RouteCacheTTL sets the TTL for positive routing entries (default 60s).
	RouteCacheTTL time.Duration
	// RouteNegativeTTL sets the TTL for negative shared-DB entries (default 10s).
	RouteNegativeTTL time.Duration
	// RouteEpochTTL optionally overrides the TTL for routing version-stamp
	// epoch keys (0 defaults to max(RouteCacheTTL*4, 5m); negative returns ErrInvalid).
	RouteEpochTTL time.Duration
	// KeyRing optionally overrides the keyring.KeyRing queried to enforce key
	// revocation status on warm byEncHash pool hits (auto-detected from
	// *keyring.AESGCMEncryptor when omitted). Custom wrappers around
	// EnvelopeEncryptor must either forward KeyRing() keyring.KeyRing or set
	// this field explicitly; attach keyring.WithCache on the manager so warm
	// pool hits stay at zero database queries while still failing closed on
	// key revocation.
	KeyRing keyring.KeyRing
}

const (
	defaultRouteCacheTTL    = 60 * time.Second
	defaultRouteNegativeTTL = 10 * time.Second
)

// cachedRouteRecord explicitly serializes EncryptedDSN (ciphertext only; NEVER
// plaintext DSN) while Record.EncryptedDSN remains json:"-" for public APIs.
type cachedRouteRecord struct {
	TenantID     string        `json:"tenant_id,omitempty"`
	Driver       dbport.Engine `json:"driver,omitempty"`
	EncryptedDSN string        `json:"encrypted_dsn,omitempty"`
	State        State         `json:"state,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at,omitempty"`
}

func routeVerKey(tenantID string) (kcache.Key, error) {
	return kcache.HostKey("tenantdb", "routever", tenantID)
}

// TenantResourceRouter routes each root UOW to either the shared default
// database.Resource or the active tenant's dedicated database.Resource.
// Implements both uow.ResourceResolver and uow.Resource.
type TenantResourceRouter struct {
	defaultRes       dbport.Resource
	defaultDriver    dbport.Engine
	defaultDSN       string
	store            Store
	encryptor        keyring.EnvelopeEncryptor
	ring             keyring.KeyRing
	cache            *PoolCache
	clock            clock.Clock
	requireDedicated bool
	routeCache       kcache.Store
	routeTTL         time.Duration
	routeNegTTL      time.Duration
	routeEpochTTL    time.Duration
}

func (r *TenantResourceRouter) now() time.Time { return clock.Effective(r.clock).Now().UTC() }

// NewTenantResourceRouter constructs a hybrid multi-tenant DB router.
func NewTenantResourceRouter(cfg RouterConfig) (*TenantResourceRouter, error) {
	if cfg.Store == nil || cfg.Encryptor == nil || cfg.Cache == nil {
		return nil, ErrInvalid
	}
	if !cfg.RequireDedicated && cfg.DefaultResource == nil {
		return nil, ErrInvalid
	}
	driver := cfg.DefaultDriver
	if driver == "" && cfg.DefaultResource != nil {
		driver = cfg.DefaultResource.Dialect().Effective().Engine
	}
	if strings.TrimSpace(cfg.DefaultDSN) != "" && driver == "" {
		return nil, fmt.Errorf("%w: DefaultDriver required when DefaultDSN is set without DefaultResource", ErrInvalid)
	}
	if cfg.RouteCacheTTL <= 0 {
		cfg.RouteCacheTTL = defaultRouteCacheTTL
	}
	if cfg.RouteNegativeTTL <= 0 {
		cfg.RouteNegativeTTL = defaultRouteNegativeTTL
	}
	if cfg.RouteEpochTTL < 0 {
		return nil, ErrInvalid
	}
	ring := cfg.KeyRing
	if ring == nil {
		if kp, ok := cfg.Encryptor.(interface{ KeyRing() keyring.KeyRing }); ok {
			ring = kp.KeyRing()
		}
	}
	return &TenantResourceRouter{
		defaultRes:       cfg.DefaultResource,
		defaultDriver:    driver,
		defaultDSN:       cfg.DefaultDSN,
		store:            cfg.Store,
		encryptor:        cfg.Encryptor,
		ring:             ring,
		cache:            cfg.Cache,
		clock:            clock.Effective(cfg.Clock),
		requireDedicated: cfg.RequireDedicated,
		routeCache:       kcache.Effective(cfg.RouteCache),
		routeTTL:         cfg.RouteCacheTTL,
		routeNegTTL:      cfg.RouteNegativeTTL,
		routeEpochTTL:    cfg.RouteEpochTTL,
	}, nil
}

func (r *TenantResourceRouter) invalidateRouteAfterCommit(ctx context.Context, tenantID string) {
	_ = uow.AfterCommit(ctx, func(hctx context.Context) error {
		r.cache.EvictTenant(tenantID)
		if kcache.BackendOf(r.routeCache) == "nop" {
			return nil
		}
		if rk, err := routeVerKey(tenantID); err == nil {
			if derr := r.routeCache.Delete(hctx, rk); derr != nil {
				slog.WarnContext(hctx, "tenantdb route cache invalidation failed", "error", derr)
				return derr
			}
		}
		return nil
	})
}

func (r *TenantResourceRouter) getRouteCached(ctx context.Context, tenantID string) (Record, bool, error) {
	if kcache.BackendOf(r.routeCache) == "nop" || uow.InWriteTransaction(ctx) {
		return r.store.Get(ctx, tenantID)
	}
	vk, err := routeVerKey(tenantID)
	if err != nil {
		return r.store.Get(ctx, tenantID)
	}
	entry, err := uow.CacheReadStamped(ctx, r.routeCache, vk, func(ver string) (kcache.Key, error) {
		return kcache.HostKey("tenantdb", "route", tenantID, ver)
	}, r.routeTTL, r.routeNegTTL, func(lctx context.Context) (kcache.Entry[cachedRouteRecord], error) {
		rec, found, gerr := r.store.Get(lctx, tenantID)
		if gerr != nil {
			return kcache.Entry[cachedRouteRecord]{}, gerr
		}
		if !found {
			return kcache.Entry[cachedRouteRecord]{Found: false}, nil
		}
		return kcache.Entry[cachedRouteRecord]{
			Found: true,
			Value: cachedRouteRecord{
				TenantID:     rec.TenantID,
				Driver:       rec.Driver,
				EncryptedDSN: rec.EncryptedDSN,
				State:        rec.State,
				UpdatedAt:    rec.UpdatedAt,
			},
		}, nil
	}, uow.WithEpochTTL(kcache.EffectiveEpochTTL(r.routeTTL, r.routeEpochTTL)))
	if err != nil {
		return Record{}, false, err
	}
	if !entry.Found {
		return Record{}, false, nil
	}
	return Record{
		TenantID:     entry.Value.TenantID,
		Driver:       entry.Value.Driver,
		EncryptedDSN: entry.Value.EncryptedDSN,
		State:        entry.Value.State,
		UpdatedAt:    entry.Value.UpdatedAt,
	}, true, nil
}

func dsnAAD(tenantID string, driver dbport.Engine) []byte {
	return []byte("tenantdb:" + tenantID + ":" + string(driver))
}

// SetTenantDatabase encrypts rawDSN using security/keyring.EnvelopeEncryptor
// with tenant-bound AAD, persists the routing record, and evicts any stale pool.
func (r *TenantResourceRouter) SetTenantDatabase(ctx context.Context, tenantID string, driver dbport.Engine, rawDSN string, state State) (Record, error) {
	if r == nil || ctx == nil {
		return Record{}, ErrInvalid
	}
	tid := strings.TrimSpace(tenantID)
	dsn := strings.TrimSpace(rawDSN)
	if tid == "" || dsn == "" || strings.ContainsRune(tid, '\x00') {
		return Record{}, ErrInvalid
	}
	dialect, err := dbport.DialectForEngine(string(driver))
	if err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	driver = dialect.Engine
	if state == "" {
		state = StateActive
	}
	if state != StateActive && state != StateDisabled {
		return Record{}, ErrInvalid
	}
	sealed, err := r.encryptor.Encrypt(ctx, PurposeDSNEncryption, []byte(dsn), dsnAAD(tid, driver))
	if err != nil {
		return Record{}, err
	}
	rec := Record{
		TenantID:     tid,
		Driver:       driver,
		EncryptedDSN: string(sealed),
		State:        state,
		UpdatedAt:    r.now().UTC(),
	}
	if err := r.store.Upsert(ctx, rec); err != nil {
		return Record{}, err
	}
	r.invalidateRouteAfterCommit(ctx, tid)
	return rec, nil
}

// RemoveTenantDatabase deletes tenantID's dedicated routing entry (returning it
// to the shared default DB) and evicts its cached pool.
func (r *TenantResourceRouter) RemoveTenantDatabase(ctx context.Context, tenantID string) error {
	if r == nil || ctx == nil {
		return ErrInvalid
	}
	tid := strings.TrimSpace(tenantID)
	if tid == "" || strings.ContainsRune(tid, '\x00') {
		return ErrInvalid
	}
	if err := r.store.Delete(ctx, tid); err != nil {
		return err
	}
	r.invalidateRouteAfterCommit(ctx, tid)
	return nil
}

// Resolve implements uow.ResourceResolver: resolves the single concrete
// uow.Resource for the active tenant scope.
func (r *TenantResourceRouter) Resolve(ctx context.Context) (uow.Resource, error) {
	if r == nil || ctx == nil {
		return nil, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	tid := b.Ref.TenantID
	if tid == "" || b.Ref.Kind == "host" {
		if r.defaultRes == nil {
			return nil, fmt.Errorf("%w: default database not configured for host scope", ErrNotFound)
		}
		return r.defaultRes, nil
	}
	rec, found, err := r.getRouteCached(ctx, tid)
	if err != nil {
		return nil, err
	}
	if !found {
		if r.requireDedicated {
			return nil, fmt.Errorf("%w: no dedicated database configured for tenant %q", ErrNotFound, tid)
		}
		return r.defaultRes, nil
	}
	if rec.TenantID != tid {
		return nil, fmt.Errorf("%w: tenant_id mismatch %q != %q", ErrInvalid, rec.TenantID, tid)
	}
	if rec.State != StateActive {
		return nil, fmt.Errorf("%w: tenant %q database is %s", ErrTenantDisabled, tid, rec.State)
	}
	// Preserve crypto-shred/key-revocation semantics even on warm byEncHash pool hits.
	if r.ring != nil {
		if kid, ok := keyring.EnvelopeKeyID([]byte(rec.EncryptedDSN)); ok {
			key, kerr := r.ring.Get(ctx, PurposeDSNEncryption, kid)
			if kerr != nil {
				r.cache.EvictTenant(tid)
				if errors.Is(kerr, keyring.ErrKeyRevoked) || errors.Is(kerr, keyring.ErrKeyNotFound) {
					return nil, fmt.Errorf("%w: %w", keyring.ErrDecryptFailed, kerr)
				}
				return nil, kerr
			}
			key.Material.Zero()
			if key.State != keyring.StateActive && key.State != keyring.StateRetiring {
				r.cache.EvictTenant(tid)
				return nil, fmt.Errorf("%w: %w", keyring.ErrDecryptFailed, keyring.ErrKeyRevoked)
			}
		}
	}
	encHash := sha256Hex(rec.EncryptedDSN)
	handle, err := r.cache.acquireWithEncryptedDSN(ctx, tid, rec.Driver, encHash, func() (string, error) {
		plainDSN, derr := r.encryptor.Decrypt(ctx, PurposeDSNEncryption, []byte(rec.EncryptedDSN), dsnAAD(tid, rec.Driver))
		if derr != nil {
			return "", derr
		}
		return string(plainDSN), nil
	})
	if err != nil {
		return nil, err
	}
	return &leasedResource{handle: handle}, nil
}

// Begin implements uow.Resource so TenantResourceRouter can also be passed directly to uow.NewManager.
func (r *TenantResourceRouter) Begin(ctx context.Context, opts uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	res, err := r.Resolve(ctx)
	if err != nil {
		return nil, nil, err
	}
	return res.Begin(ctx, opts)
}

// TargetDB identifies one physical database target for MigrateAll / SeedAll.
type TargetDB struct {
	Driver    dbport.Engine
	DSN       string
	IsDefault bool
}

// BatchReport summarizes MigrateAll or SeedAll execution.
type BatchReport struct {
	TargetsExecuted int
	Deduplicated    int
}

// MigrateAll runs migrateFn once per unique physical (Driver, DSN) across the
// default shared DB and all active dedicated tenant DBs (deduplicating shared DSNs).
func (r *TenantResourceRouter) MigrateAll(ctx context.Context, migrateFn func(ctx context.Context, target TargetDB) error) (BatchReport, error) {
	if r == nil || ctx == nil || migrateFn == nil {
		return BatchReport{}, ErrInvalid
	}
	records, err := r.store.List(ctx)
	if err != nil {
		return BatchReport{}, err
	}
	seen := map[string]bool{}
	var rep BatchReport

	runOne := func(t TargetDB) error {
		k := string(t.Driver) + "\x00" + t.DSN
		if seen[k] {
			rep.Deduplicated++
			return nil
		}
		seen[k] = true
		if err := migrateFn(ctx, t); err != nil {
			return err
		}
		rep.TargetsExecuted++
		return nil
	}

	if r.defaultDSN != "" {
		if err := runOne(TargetDB{Driver: r.defaultDriver, DSN: r.defaultDSN, IsDefault: true}); err != nil {
			return rep, err
		}
	}
	for _, rec := range records {
		if rec.State != StateActive {
			continue
		}
		plain, err := r.encryptor.Decrypt(ctx, PurposeDSNEncryption, []byte(rec.EncryptedDSN), dsnAAD(rec.TenantID, rec.Driver))
		if err != nil {
			return rep, err
		}
		if err := runOne(TargetDB{Driver: rec.Driver, DSN: string(plain)}); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// SeedAll runs seedFn for every tenant in tenantIDs, resolving each tenant's
// effective TargetDB (dedicated DB if active, or shared default DB otherwise).
func (r *TenantResourceRouter) SeedAll(ctx context.Context, tenantIDs []string, seedFn func(ctx context.Context, tenantID string, target TargetDB) error) (BatchReport, error) {
	if r == nil || ctx == nil || seedFn == nil {
		return BatchReport{}, ErrInvalid
	}
	var rep BatchReport
	for _, tid := range tenantIDs {
		tid = strings.TrimSpace(tid)
		if tid == "" {
			continue
		}
		rec, found, err := r.store.Get(ctx, tid)
		if err != nil {
			return rep, err
		}
		target := TargetDB{Driver: r.defaultDriver, DSN: r.defaultDSN, IsDefault: true}
		if found {
			if rec.TenantID != tid {
				return rep, fmt.Errorf("%w: tenant_id mismatch %q != %q", ErrInvalid, rec.TenantID, tid)
			}
			if rec.State != StateActive {
				continue
			}
			plain, err := r.encryptor.Decrypt(ctx, PurposeDSNEncryption, []byte(rec.EncryptedDSN), dsnAAD(rec.TenantID, rec.Driver))
			if err != nil {
				return rep, err
			}
			target = TargetDB{Driver: rec.Driver, DSN: string(plain)}
		} else if r.requireDedicated {
			return rep, fmt.Errorf("%w: no dedicated database configured for tenant %q", ErrNotFound, tid)
		} else if strings.TrimSpace(r.defaultDSN) == "" {
			return rep, fmt.Errorf("%w: default DSN not configured for tenant %q", ErrInvalid, tid)
		}
		if err := seedFn(ctx, tid, target); err != nil {
			return rep, err
		}
		rep.TargetsExecuted++
	}
	return rep, nil
}

var (
	_ uow.ResourceResolver = (*TenantResourceRouter)(nil)
	_ uow.Resource         = (*TenantResourceRouter)(nil)
)
