package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

// LoginThrottlePolicy configures three-dimensional atomic pre-deduction
// exponential backoff for login brute-force defense:
//  1. (account, source): tightest targeted credential stuffing protection
//  2. source: password spraying across accounts from one IP/source
//  3. account: distributed brute force across many sources (bypassed for familiar sources)
type LoginThrottlePolicy struct {
	AccountSourceThreshold int64
	AccountSourceWindow    time.Duration
	AccountSourceBaseDelay time.Duration
	AccountSourceMaxDelay  time.Duration

	SourceThreshold int64
	SourceWindow    time.Duration
	SourceBaseDelay time.Duration
	SourceMaxDelay  time.Duration

	AccountThreshold int64
	AccountWindow    time.Duration
	AccountBaseDelay time.Duration
	AccountMaxDelay  time.Duration

	FamiliarTTL time.Duration
}

// DefaultLoginThrottlePolicy returns balanced production defaults.
func DefaultLoginThrottlePolicy() LoginThrottlePolicy {
	return LoginThrottlePolicy{
		AccountSourceThreshold: 5,
		AccountSourceWindow:    15 * time.Minute,
		AccountSourceBaseDelay: 2 * time.Second,
		AccountSourceMaxDelay:  15 * time.Minute,

		SourceThreshold: 30,
		SourceWindow:    15 * time.Minute,
		SourceBaseDelay: 5 * time.Second,
		SourceMaxDelay:  30 * time.Minute,

		AccountThreshold: 20,
		AccountWindow:    30 * time.Minute,
		AccountBaseDelay: 5 * time.Second,
		AccountMaxDelay:  30 * time.Minute,

		FamiliarTTL: 30 * 24 * time.Hour,
	}
}

// Validate checks that all thresholds, windows, and backoff bounds are positive.
func (p LoginThrottlePolicy) Validate() error {
	if p.AccountSourceThreshold <= 0 || p.AccountSourceWindow <= 0 || p.AccountSourceBaseDelay <= 0 || p.AccountSourceMaxDelay < p.AccountSourceBaseDelay {
		return ErrInvalid
	}
	if p.SourceThreshold <= 0 || p.SourceWindow <= 0 || p.SourceBaseDelay <= 0 || p.SourceMaxDelay < p.SourceBaseDelay {
		return ErrInvalid
	}
	if p.AccountThreshold <= 0 || p.AccountWindow <= 0 || p.AccountBaseDelay <= 0 || p.AccountMaxDelay < p.AccountBaseDelay {
		return ErrInvalid
	}
	if p.FamiliarTTL <= 0 {
		return ErrInvalid
	}
	return nil
}

// LoginDecision reports whether a login attempt is permitted before expensive
// password hashing runs.
type LoginDecision struct {
	Allowed        bool
	Dimension      string // "account_source", "source", "account", or ""
	RetryAfter     time.Duration
	FamiliarSource bool
}

// LoginThrottleStore atomically reserves attempts across all three dimensions
// and records successful logins (clearing streak + marking familiar source).
// Both MemoryLoginThrottleStore and Redis Lua backends implement this contract.
type LoginThrottleStore interface {
	Reserve(ctx context.Context, tenantID, accountHash, sourceKey string, policy LoginThrottlePolicy, now time.Time) (LoginDecision, error)
	RecordSuccess(ctx context.Context, tenantID, accountHash, sourceKey string, policy LoginThrottlePolicy, now time.Time) error
}

// BackoffDelay calculates capped exponential backoff once attempts exceed threshold.
func BackoffDelay(attempts, threshold int64, base, maxDelay time.Duration) time.Duration {
	if attempts < threshold {
		return 0
	}
	exp := attempts - threshold
	if exp > 30 {
		return maxDelay
	}
	mult := math.Pow(2, float64(exp))
	d := time.Duration(float64(base) * mult)
	if d <= 0 || d > maxDelay {
		return maxDelay
	}
	return d
}

// HashLoginAccount normalizes and hashes an account identifier (email/username)
// with SHA-256 so raw PII never enters cache or Redis keys.
func HashLoginAccount(account string) string {
	norm := strings.ToLower(strings.TrimSpace(account))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:16])
}

// LoginThrottler orchestrates three-dimensional pre-deduction login throttling.
type LoginThrottler struct {
	store  LoginThrottleStore
	policy LoginThrottlePolicy
	clock  clock.Clock
}

func (t *LoginThrottler) now() time.Time { return clock.Effective(t.clock).Now().UTC() }

// LoginThrottlerOption customizes LoginThrottler.
type LoginThrottlerOption func(*LoginThrottler)

// WithLoginClock overrides the clock used by LoginThrottler.
func WithLoginClock(c clock.Clock) LoginThrottlerOption {
	return func(t *LoginThrottler) {
		if c != nil {
			t.clock = c
		}
	}
}

// NewLoginThrottler creates a LoginThrottler with validated policy and store.
func NewLoginThrottler(store LoginThrottleStore, policy LoginThrottlePolicy, opts ...LoginThrottlerOption) (*LoginThrottler, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	t := &LoginThrottler{
		store:  store,
		policy: policy,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	t.clock = clock.Effective(t.clock)
	return t, nil
}

// Reserve atomically checks all three dimensions and pre-deducts one attempt
// BEFORE password verification runs, preventing concurrent race bypass.
func (t *LoginThrottler) Reserve(ctx context.Context, tenantID, account, source string) (LoginDecision, error) {
	if ctx == nil || strings.TrimSpace(account) == "" || strings.TrimSpace(source) == "" {
		return LoginDecision{}, ErrInvalid
	}
	return t.store.Reserve(ctx, strings.TrimSpace(tenantID), HashLoginAccount(account), strings.TrimSpace(source), t.policy, t.now().UTC())
}

// ReserveHTTP extracts the untamperable client IP from transport/http.ClientFromContext
// and delegates to Reserve.
func (t *LoginThrottler) ReserveHTTP(ctx context.Context, tenantID, account string) (LoginDecision, error) {
	ci, ok := pghttp.ClientFromContext(ctx)
	if !ok || !ci.IP.IsValid() {
		return LoginDecision{}, ErrInvalid
	}
	return t.Reserve(ctx, tenantID, account, ci.IP.String())
}

// RecordSuccess clears the (account, source) streak, refunds the pre-deducted
// source/account counters, and marks source as a familiar source for account.
func (t *LoginThrottler) RecordSuccess(ctx context.Context, tenantID, account, source string) error {
	if ctx == nil || strings.TrimSpace(account) == "" || strings.TrimSpace(source) == "" {
		return ErrInvalid
	}
	return t.store.RecordSuccess(ctx, strings.TrimSpace(tenantID), HashLoginAccount(account), strings.TrimSpace(source), t.policy, t.now().UTC())
}

// RecordSuccessHTTP extracts the trusted client IP from ctx and delegates to RecordSuccess.
func (t *LoginThrottler) RecordSuccessHTTP(ctx context.Context, tenantID, account string) error {
	ci, ok := pghttp.ClientFromContext(ctx)
	if !ok || !ci.IP.IsValid() {
		return ErrInvalid
	}
	return t.RecordSuccess(ctx, tenantID, account, ci.IP.String())
}

type throttleCounter struct {
	attempts    int64
	expiresAt   time.Time
	nextAllowed time.Time
}

// MemoryLoginThrottleStore is a thread-safe in-process LoginThrottleStore.
type MemoryLoginThrottleStore struct {
	mu         sync.Mutex
	counters   map[string]throttleCounter
	familiar   map[string]time.Time
	maxEntries int
	ops        uint64
}

// NewMemoryLoginThrottleStore creates an in-process LoginThrottleStore.
func NewMemoryLoginThrottleStore() *MemoryLoginThrottleStore {
	return &MemoryLoginThrottleStore{
		counters:   make(map[string]throttleCounter),
		familiar:   make(map[string]time.Time),
		maxEntries: defaultMemoryMaxEntries,
	}
}

var loginKeyReplacer = strings.NewReplacer("%", "%25", ":", "%3A", "{", "%7B", "}", "%7D")

func escapeLoginKeyPart(s string) string {
	return loginKeyReplacer.Replace(s)
}

func loginKeys(tenantID, accountHash, sourceKey string) (asKey, srcKey, accKey, famKey string) {
	tenantPart := "g"
	if tenantID != "" {
		tenantPart = "t_" + escapeLoginKeyPart(tenantID)
	}
	escAcc := escapeLoginKeyPart(accountHash)
	escSrc := escapeLoginKeyPart(sourceKey)
	asKey = "lt:as:" + tenantPart + ":" + escAcc + ":" + escSrc
	srcKey = "lt:src:" + tenantPart + ":" + escSrc
	accKey = "lt:acc:" + tenantPart + ":" + escAcc
	famKey = "lt:fam:" + tenantPart + ":" + escAcc + ":" + escSrc
	return
}

func (m *MemoryLoginThrottleStore) gcExpiredLocked(now time.Time) {
	for k, c := range m.counters {
		if !now.Before(c.expiresAt) && !now.Before(c.nextAllowed) {
			delete(m.counters, k)
		}
	}
	for k, exp := range m.familiar {
		if !now.Before(exp) {
			delete(m.familiar, k)
		}
	}
}

func (m *MemoryLoginThrottleStore) maybeGCLocked(now time.Time) {
	m.ops++
	if m.ops%memoryGCInterval == 0 {
		m.gcExpiredLocked(now)
	}
}

func (m *MemoryLoginThrottleStore) getActive(key string, now time.Time) throttleCounter {
	c, ok := m.counters[key]
	if !ok || (!now.Before(c.expiresAt) && !now.Before(c.nextAllowed)) {
		delete(m.counters, key)
		return throttleCounter{}
	}
	return c
}

func (m *MemoryLoginThrottleStore) Reserve(ctx context.Context, tenantID, accountHash, sourceKey string, policy LoginThrottlePolicy, now time.Time) (LoginDecision, error) {
	if ctx == nil || accountHash == "" || sourceKey == "" {
		return LoginDecision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return LoginDecision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maybeGCLocked(now)

	asKey, srcKey, accKey, famKey := loginKeys(tenantID, accountHash, sourceKey)

	famExp, famOK := m.familiar[famKey]
	isFamiliar := famOK && now.Before(famExp)
	if famOK && !isFamiliar {
		delete(m.familiar, famKey)
	}

	asC := m.getActive(asKey, now)
	srcC := m.getActive(srcKey, now)
	accC := m.getActive(accKey, now)

	// 1. Check active backoff across dimensions (account dimension exempt when familiar).
	var blockedDim string
	var maxRetry time.Duration
	check := func(dim string, c throttleCounter) {
		if now.Before(c.nextAllowed) {
			d := c.nextAllowed.Sub(now)
			if d > maxRetry {
				maxRetry = d
				blockedDim = dim
			}
		}
	}
	check("account_source", asC)
	check("source", srcC)
	if !isFamiliar {
		check("account", accC)
	}
	if blockedDim != "" {
		return LoginDecision{
			Allowed:        false,
			Dimension:      blockedDim,
			RetryAfter:     maxRetry,
			FamiliarSource: isFamiliar,
		}, nil
	}

	// Capacity guard: never evict active brute-force counters; fail closed if full after GC.
	if m.maxEntries > 0 {
		needed := 0
		if _, ok := m.counters[asKey]; !ok {
			needed++
		}
		if _, ok := m.counters[srcKey]; !ok {
			needed++
		}
		if !isFamiliar {
			if _, ok := m.counters[accKey]; !ok {
				needed++
			}
		}
		if needed > 0 && len(m.counters)+needed > m.maxEntries {
			m.gcExpiredLocked(now)
			if len(m.counters)+needed > m.maxEntries {
				return LoginDecision{}, ErrBackendUnavailable
			}
		}
	}

	// 2. Atomically pre-deduct (increment) all 3 dimensions and schedule backoff
	//    for subsequent attempts if this attempt reaches or exceeds a threshold.
	bump := func(key string, c throttleCounter, threshold int64, window, base, maxD time.Duration) {
		if c.attempts == 0 || !now.Before(c.expiresAt) {
			c.attempts = 0
			c.expiresAt = now.Add(window)
		}
		c.attempts++
		if delay := BackoffDelay(c.attempts, threshold, base, maxD); delay > 0 {
			c.nextAllowed = now.Add(delay)
			if c.nextAllowed.After(c.expiresAt) {
				c.expiresAt = c.nextAllowed
			}
		}
		m.counters[key] = c
	}

	bump(asKey, asC, policy.AccountSourceThreshold, policy.AccountSourceWindow, policy.AccountSourceBaseDelay, policy.AccountSourceMaxDelay)
	bump(srcKey, srcC, policy.SourceThreshold, policy.SourceWindow, policy.SourceBaseDelay, policy.SourceMaxDelay)
	if !isFamiliar {
		bump(accKey, accC, policy.AccountThreshold, policy.AccountWindow, policy.AccountBaseDelay, policy.AccountMaxDelay)
	}

	return LoginDecision{
		Allowed:        true,
		FamiliarSource: isFamiliar,
	}, nil
}

func (m *MemoryLoginThrottleStore) RecordSuccess(ctx context.Context, tenantID, accountHash, sourceKey string, policy LoginThrottlePolicy, now time.Time) error {
	if ctx == nil || accountHash == "" || sourceKey == "" {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maybeGCLocked(now)

	asKey, srcKey, accKey, famKey := loginKeys(tenantID, accountHash, sourceKey)

	famExp, famOK := m.familiar[famKey]
	wasFamiliar := famOK && now.Before(famExp)

	delete(m.counters, asKey)

	refund := func(k string, threshold int64, base, maxD time.Duration) {
		c, ok := m.counters[k]
		if !ok || (!now.Before(c.expiresAt) && !now.Before(c.nextAllowed)) {
			delete(m.counters, k)
			return
		}
		if c.attempts <= 1 {
			delete(m.counters, k)
			return
		}
		c.attempts--
		if c.attempts < threshold {
			c.nextAllowed = time.Time{}
		} else if now.Before(c.nextAllowed) {
			delay := BackoffDelay(c.attempts, threshold, base, maxD)
			if delay <= 0 {
				c.nextAllowed = time.Time{}
			} else if candidate := now.Add(delay); candidate.Before(c.nextAllowed) {
				c.nextAllowed = candidate
			}
		}
		m.counters[k] = c
	}

	// Refund the single pre-deducted attempt from source, and from account ONLY
	// when the source was not already familiar (since familiar Reserve skipped accKey).
	refund(srcKey, policy.SourceThreshold, policy.SourceBaseDelay, policy.SourceMaxDelay)
	if !wasFamiliar {
		refund(accKey, policy.AccountThreshold, policy.AccountBaseDelay, policy.AccountMaxDelay)
	}

	// Bound familiar map size fail-safely (evicting earliest-expiring familiar entry only tightens protection).
	if m.maxEntries > 0 {
		if _, exists := m.familiar[famKey]; !exists && len(m.familiar) >= m.maxEntries {
			m.gcExpiredLocked(now)
			if len(m.familiar) >= m.maxEntries {
				var victim string
				var earliest time.Time
				for k, exp := range m.familiar {
					if victim == "" || exp.Before(earliest) {
						victim, earliest = k, exp
					}
				}
				if victim != "" {
					delete(m.familiar, victim)
				}
			}
		}
	}
	m.familiar[famKey] = now.Add(policy.FamiliarTTL)
	return nil
}

var _ LoginThrottleStore = (*MemoryLoginThrottleStore)(nil)
