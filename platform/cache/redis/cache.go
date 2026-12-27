// Package redis provides Redis-backed implementations of platform/cache.Store,
// platform/cache.EphemeralStore, platform/lock.Locker, platform/ratelimit.Store,
// and platform/ratelimit.LoginThrottleStore using atomic Redis Lua scripts.
package redis

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

type flight struct {
	done   chan struct{}
	value  []byte
	err    error
	fenced bool
}

// Cache implements platform/cache.Store on top of a go-redis UniversalClient
// with tenant/scope/host key isolation, batch MGET/MSET, and in-process
// singleflight stampede protection.
type Cache struct {
	client      goredis.UniversalClient
	application string
	version     string
	prefix      string

	mu      sync.Mutex
	flights map[string]*flight
}

// Option customizes Redis adapters.
type Option func(*config)

type config struct {
	prefix    string
	prefixSet bool
	clock     clock.Clock
}

// WithPrefix sets a global Redis key prefix (default "pg:").
func WithPrefix(prefix string) Option {
	return func(c *config) {
		c.prefix = prefix
		c.prefixSet = true
	}
}

// WithClock overrides the clock used by Redis adapters that compute local
// lease expiry timestamps (such as Locker).
func WithClock(clk clock.Clock) Option {
	return func(c *config) {
		if clk != nil {
			c.clock = clk
		}
	}
}

var hashTagReplacer = strings.NewReplacer("%", "%25", "{", "%7B", "}", "%7D", ":", "%3A")

func escapeHashTag(s string) string {
	return hashTagReplacer.Replace(s)
}

func resolveConfig(opts []Option) config {
	cfg := config{prefix: "pg:"}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	cfg.clock = clock.Effective(cfg.clock)
	return cfg
}

func resolvePrefix(opts []Option) string {
	return resolveConfig(opts).prefix
}

// NewCache creates a Redis-backed cache.Store.
func NewCache(client goredis.UniversalClient, application, version string, opts ...Option) (*Cache, error) {
	if client == nil || strings.TrimSpace(application) != application || application == "" ||
		strings.TrimSpace(version) != version || version == "" {
		return nil, cache.ErrInvalid
	}
	return &Cache{
		client:      client,
		application: application,
		version:     version,
		prefix:      resolvePrefix(opts),
		flights:     make(map[string]*flight),
	}, nil
}

func (c *Cache) fullKey(ctx context.Context, r cache.Resource) (string, error) {
	k, err := cache.Key(ctx, c.application, c.version, r)
	if err != nil {
		return "", err
	}
	return c.prefix + "c:" + k, nil
}

func (c *Cache) Get(ctx context.Context, r cache.Resource) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, cache.ErrInvalid
	}
	k, err := c.fullKey(ctx, r)
	if err != nil {
		return nil, false, err
	}
	val, err := c.client.Get(ctx, k).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return val, true, nil
}

func (c *Cache) Set(ctx context.Context, r cache.Resource, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return cache.ErrInvalid
	}
	k, err := c.fullKey(ctx, r)
	if err != nil {
		return err
	}
	c.fenceFlight(k)
	return c.client.Set(ctx, k, value, ttl).Err()
}

func (c *Cache) Delete(ctx context.Context, r cache.Resource) error {
	if ctx == nil {
		return cache.ErrInvalid
	}
	k, err := c.fullKey(ctx, r)
	if err != nil {
		return err
	}
	c.fenceFlight(k)
	return c.client.Del(ctx, k).Err()
}

func (c *Cache) GetMany(ctx context.Context, resources []cache.Resource) (map[cache.Resource][]byte, error) {
	if ctx == nil {
		return nil, cache.ErrInvalid
	}
	if len(resources) == 0 {
		return map[cache.Resource][]byte{}, nil
	}
	keys := make([]string, len(resources))
	for i, r := range resources {
		k, err := c.fullKey(ctx, r)
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}
	pipe := c.client.Pipeline()
	cmds := make([]*goredis.StringCmd, len(keys))
	for i, k := range keys {
		cmds[i] = pipe.Get(ctx, k)
	}
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, goredis.Nil) {
		return nil, err
	}
	out := make(map[cache.Resource][]byte, len(resources))
	for i, cmd := range cmds {
		val, cerr := cmd.Bytes()
		if errors.Is(cerr, goredis.Nil) {
			continue
		}
		if cerr != nil {
			return nil, cerr
		}
		out[resources[i]] = val
	}
	return out, nil
}

func (c *Cache) SetMany(ctx context.Context, items []cache.Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return cache.ErrInvalid
	}
	if len(items) == 0 {
		return nil
	}
	keys := make([]string, len(items))
	for i, it := range items {
		k, err := c.fullKey(ctx, it.Resource)
		if err != nil {
			return err
		}
		keys[i] = k
	}
	pipe := c.client.Pipeline()
	for i, k := range keys {
		c.fenceFlight(k)
		pipe.Set(ctx, k, items[i].Value, ttl)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (c *Cache) Load(ctx context.Context, r cache.Resource, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, cache.ErrInvalid
	}
	if val, hit, err := c.Get(ctx, r); err != nil || hit {
		return val, err
	}
	k, err := c.fullKey(ctx, r)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if f := c.flights[k]; f != nil && !f.fenced {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return append([]byte(nil), f.value...), f.err
		}
	}
	f := &flight{done: make(chan struct{})}
	c.flights[k] = f
	c.mu.Unlock()

	defer func() {
		if p := recover(); p != nil {
			c.finishFlight(k, f, nil, cache.ErrInvalid)
			panic(p)
		}
	}()

	val, err := load(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && !c.isFenced(f) {
		_ = c.client.Set(ctx, k, val, ttl).Err()
	}
	c.finishFlight(k, f, val, err)
	return append([]byte(nil), val...), err
}

func (c *Cache) fenceFlight(k string) {
	c.mu.Lock()
	if f := c.flights[k]; f != nil {
		f.fenced = true
	}
	c.mu.Unlock()
}

func (c *Cache) isFenced(f *flight) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return f.fenced
}

func (c *Cache) finishFlight(k string, f *flight, val []byte, err error) {
	c.mu.Lock()
	f.value = append([]byte(nil), val...)
	f.err = err
	if c.flights[k] == f {
		delete(c.flights, k)
	}
	close(f.done)
	c.mu.Unlock()
}

var _ cache.Store = (*Cache)(nil)
