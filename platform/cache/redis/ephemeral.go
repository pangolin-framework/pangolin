package redis

import (
	"context"
	"errors"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/pangolin-framework/pangolin/platform/cache"
)

var (
	scriptGetAndDelete = goredis.NewScript(`
local v = redis.call("GET", KEYS[1])
if v then
  redis.call("DEL", KEYS[1])
  return v
end
return false
`)

	scriptCompareAndSwap = goredis.NewScript(`
local cur = redis.call("GET", KEYS[1])
if cur == ARGV[1] then
  redis.call("SET", KEYS[1], ARGV[2], "PX", tonumber(ARGV[3]))
  return 1
end
return 0
`)

	scriptIncrementWindow = goredis.NewScript(`
local count = redis.call("INCRBY", KEYS[1], tonumber(ARGV[1]))
local pttl = redis.call("PTTL", KEYS[1])
if pttl < 0 then
  redis.call("PEXPIRE", KEYS[1], tonumber(ARGV[2]))
  pttl = tonumber(ARGV[2])
end
return {count, pttl}
`)
)

// EphemeralStore implements platform/cache.EphemeralStore using atomic Redis
// commands and Lua scripts for multi-instance auth challenges, device
// registrations, replay nonces, and window counters.
type EphemeralStore struct {
	client goredis.UniversalClient
	prefix string
}

// NewEphemeralStore creates a Redis-backed cache.EphemeralStore.
func NewEphemeralStore(client goredis.UniversalClient, opts ...Option) (*EphemeralStore, error) {
	if client == nil {
		return nil, cache.ErrInvalid
	}
	return &EphemeralStore{
		client: client,
		prefix: resolvePrefix(opts),
	}, nil
}

func validKey(key string) bool {
	return key != "" && strings.TrimSpace(key) == key
}

func (s *EphemeralStore) k(key string) string { return s.prefix + "eph:" + key }

func (s *EphemeralStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || !validKey(key) || ttl <= 0 {
		return false, cache.ErrInvalid
	}
	return s.client.SetNX(ctx, s.k(key), value, ttl).Result()
}

func (s *EphemeralStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if ctx == nil || !validKey(key) {
		return nil, false, cache.ErrInvalid
	}
	val, err := s.client.Get(ctx, s.k(key)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return val, true, nil
}

func (s *EphemeralStore) GetAndDelete(ctx context.Context, key string) ([]byte, bool, error) {
	if ctx == nil || !validKey(key) {
		return nil, false, cache.ErrInvalid
	}
	res, err := scriptGetAndDelete.Run(ctx, s.client, []string{s.k(key)}).Result()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if res == nil {
		return nil, false, nil
	}
	switch v := res.(type) {
	case string:
		return []byte(v), true, nil
	case []byte:
		return v, true, nil
	default:
		return nil, false, nil
	}
}

func (s *EphemeralStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || !validKey(key) || ttl <= 0 {
		return false, cache.ErrInvalid
	}
	ms := max(int64(1), ttl.Milliseconds())
	n, err := scriptCompareAndSwap.Run(ctx, s.client, []string{s.k(key)}, expected, next, ms).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *EphemeralStore) Delete(ctx context.Context, key string) error {
	if ctx == nil || !validKey(key) {
		return cache.ErrInvalid
	}
	return s.client.Del(ctx, s.k(key)).Err()
}

func (s *EphemeralStore) IncrementWindow(ctx context.Context, key string, delta int64, window time.Duration) (cache.WindowCounter, error) {
	if ctx == nil || !validKey(key) || delta <= 0 || window <= 0 {
		return cache.WindowCounter{}, cache.ErrInvalid
	}
	ms := max(int64(1), window.Milliseconds())
	res, err := scriptIncrementWindow.Run(ctx, s.client, []string{s.k(key)}, delta, ms).Int64Slice()
	if err != nil {
		return cache.WindowCounter{}, err
	}
	if len(res) != 2 {
		return cache.WindowCounter{}, cache.ErrInvalid
	}
	return cache.WindowCounter{
		Count:        res[0],
		RemainingTTL: time.Duration(res[1]) * time.Millisecond,
	}, nil
}

var _ cache.EphemeralStore = (*EphemeralStore)(nil)
