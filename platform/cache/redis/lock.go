package redis

import (
	"context"
	"crypto/rand"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/lock"
)

var (
	// Atomically acquires the lock key with NX PX and increments the monotonic fencing counter.
	scriptLockAcquire = goredis.NewScript(`
local ok = redis.call("SET", KEYS[1], ARGV[1], "NX", "PX", tonumber(ARGV[2]))
if not ok then
  return 0
end
return redis.call("INCR", KEYS[2])
`)

	scriptLockRenew = goredis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], tonumber(ARGV[2]))
end
return 0
`)

	scriptLockRelease = goredis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)
)

// Locker implements platform/lock.Locker using atomic Redis Lua scripts with
// lease renewal and strictly monotonic cross-instance fencing tokens.
type Locker struct {
	client goredis.UniversalClient
	prefix string
	clock  clock.Clock
}

// NewLocker creates a Redis Lua distributed Locker.
func NewLocker(client goredis.UniversalClient, opts ...Option) (*Locker, error) {
	if client == nil {
		return nil, lock.ErrInvalid
	}
	cfg := resolveConfig(opts)
	return &Locker{
		client: client,
		prefix: cfg.prefix,
		clock:  cfg.clock,
	}, nil
}

func effectiveRedisTTL(ttl time.Duration) (int64, time.Duration) {
	ms := max(int64(1), ttl.Milliseconds())
	if ttl >= time.Millisecond {
		return ms, time.Duration(ms) * time.Millisecond
	}
	return ms, ttl
}

func (l *Locker) Acquire(ctx context.Context, key string, ttl time.Duration) (lock.Lease, error) {
	if ctx == nil || !lock.ValidKey(key) || ttl <= 0 {
		return nil, lock.ErrInvalid
	}
	tok := rand.Text()
	ms, effTTL := effectiveRedisTTL(ttl)
	// Use Redis hash tags {key} (with {/} escaped) so lock and fence keys always map to the same Redis Cluster slot.
	tag := escapeHashTag(key)
	lockKey := l.prefix + "lk:{" + tag + "}"
	fenceKey := l.prefix + "lkf:{" + tag + "}"

	clk := clock.Effective(l.clock)
	start := clk.Now()
	fence, err := scriptLockAcquire.Run(ctx, l.client, []string{lockKey, fenceKey}, tok, ms).Int64()
	if err != nil {
		return nil, err
	}
	if fence == 0 {
		return nil, lock.ErrNotAcquired
	}
	return &redisLease{
		client:  l.client,
		key:     key,
		lockKey: lockKey,
		token:   tok,
		fence:   uint64(fence),
		clock:   clk,
		expires: start.Add(effTTL),
	}, nil
}

type redisLease struct {
	client   goredis.UniversalClient
	key      string
	lockKey  string
	token    string
	fence    uint64
	clock    clock.Clock
	opMu     sync.Mutex
	mu       sync.Mutex
	expires  time.Time
	released bool
}

func (l *redisLease) Key() string          { return l.key }
func (l *redisLease) Token() string        { return l.token }
func (l *redisLease) FencingToken() uint64 { return l.fence }
func (l *redisLease) ExpiresAt() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expires
}

func (l *redisLease) Renew(ctx context.Context, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return lock.ErrInvalid
	}
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return lock.ErrLeaseLost
	}
	l.mu.Unlock()

	ms, effTTL := effectiveRedisTTL(ttl)
	start := clock.Effective(l.clock).Now()
	n, err := scriptLockRenew.Run(ctx, l.client, []string{l.lockKey}, l.token, ms).Int64()
	if err != nil {
		return err
	}
	if n == 0 {
		return lock.ErrLeaseLost
	}
	l.mu.Lock()
	l.expires = start.Add(effTTL)
	l.mu.Unlock()
	return nil
}

func (l *redisLease) Release(ctx context.Context) error {
	if ctx == nil {
		return lock.ErrInvalid
	}
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()

	n, err := scriptLockRelease.Run(ctx, l.client, []string{l.lockKey}, l.token).Int64()
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.released = true
	l.mu.Unlock()
	if n == 0 {
		return lock.ErrLeaseLost
	}
	return nil
}

var _ lock.Locker = (*Locker)(nil)
