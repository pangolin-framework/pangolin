package redis

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
)

// KernelCache implements kernel/cache.Store on top of a go-redis UniversalClient
// using collision-free key encoding, pipelined batch operations, and in-process
// singleflight coalescing with write/delete fencing.
type KernelCache struct {
	client goredis.UniversalClient
	prefix string

	mu      sync.Mutex
	flights map[string]*flight
}

var (
	_ kcache.Store            = (*KernelCache)(nil)
	_ kcache.BackendDescriber = (*KernelCache)(nil)
)

// NewKernelCache creates a Redis-backed kernel/cache.Store.
func NewKernelCache(client goredis.UniversalClient, opts ...Option) (*KernelCache, error) {
	if client == nil {
		return nil, kcache.ErrInvalid
	}
	prefix := strings.TrimSuffix(resolvePrefix(opts), ":")
	if prefix != "" {
		if _, err := kcache.Encode(prefix, kcache.Key{Namespace: "n", Partition: "p", Kind: "k", ID: "i"}); err != nil {
			return nil, err
		}
	}
	return &KernelCache{
		client:  client,
		prefix:  prefix,
		flights: make(map[string]*flight),
	}, nil
}

// Backend implements kernel/cache.BackendDescriber.
func (*KernelCache) Backend() string { return "redis" }

func (c *KernelCache) fullKey(k kcache.Key) (string, error) {
	return kcache.Encode(c.prefix, k)
}

func (c *KernelCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, kcache.ErrInvalid
	}
	ek, err := c.fullKey(k)
	if err != nil {
		return nil, false, err
	}
	val, err := c.client.Get(ctx, ek).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return val, true, nil
}

func (c *KernelCache) Set(ctx context.Context, k kcache.Key, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return kcache.ErrInvalid
	}
	ek, err := c.fullKey(k)
	if err != nil {
		return err
	}
	c.fenceFlight(ek)
	return c.client.Set(ctx, ek, value, ttl).Err()
}

func (c *KernelCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.DeleteMany(ctx, k)
}

func (c *KernelCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	if ctx == nil {
		return kcache.ErrInvalid
	}
	if len(keys) == 0 {
		return ctx.Err()
	}
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := c.fullKey(k)
		if err != nil {
			return err
		}
		encoded[i] = ek
	}
	for _, ek := range encoded {
		c.fenceFlight(ek)
	}
	return c.client.Del(ctx, encoded...).Err()
}

func (c *KernelCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	if ctx == nil {
		return nil, kcache.ErrInvalid
	}
	if len(keys) == 0 {
		return map[kcache.Key][]byte{}, nil
	}
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := c.fullKey(k)
		if err != nil {
			return nil, err
		}
		encoded[i] = ek
	}
	pipe := c.client.Pipeline()
	cmds := make([]*goredis.StringCmd, len(encoded))
	for i, ek := range encoded {
		cmds[i] = pipe.Get(ctx, ek)
	}
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, goredis.Nil) {
		return nil, err
	}
	out := make(map[kcache.Key][]byte, len(keys))
	for i, cmd := range cmds {
		val, cerr := cmd.Bytes()
		if errors.Is(cerr, goredis.Nil) {
			continue
		}
		if cerr != nil {
			return nil, cerr
		}
		out[keys[i]] = val
	}
	return out, nil
}

func (c *KernelCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return kcache.ErrInvalid
	}
	if len(items) == 0 {
		return nil
	}
	encoded := make([]string, len(items))
	for i, it := range items {
		ek, err := c.fullKey(it.Key)
		if err != nil {
			return err
		}
		encoded[i] = ek
	}
	pipe := c.client.Pipeline()
	for i, ek := range encoded {
		c.fenceFlight(ek)
		pipe.Set(ctx, ek, items[i].Value, ttl)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (c *KernelCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, kcache.ErrInvalid
	}
	if val, hit, err := c.Get(ctx, k); err != nil || hit {
		return val, err
	}
	ek, err := c.fullKey(k)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if f := c.flights[ek]; f != nil && !f.fenced {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return append([]byte(nil), f.value...), f.err
		}
	}
	f := &flight{done: make(chan struct{})}
	c.flights[ek] = f
	c.mu.Unlock()

	defer func() {
		if p := recover(); p != nil {
			c.finishFlight(ek, f, nil, kcache.ErrInvalid)
			panic(p)
		}
	}()

	val, err := load(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && !c.isFenced(f) {
		_ = c.client.Set(ctx, ek, val, ttl).Err()
	}
	c.finishFlight(ek, f, val, err)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), val...), nil
}

func (c *KernelCache) fenceFlight(ek string) {
	c.mu.Lock()
	if f := c.flights[ek]; f != nil {
		f.fenced = true
	}
	c.mu.Unlock()
}

func (c *KernelCache) isFenced(f *flight) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return f.fenced
}

func (c *KernelCache) finishFlight(ek string, f *flight, val []byte, err error) {
	c.mu.Lock()
	if err == nil {
		f.value = append([]byte(nil), val...)
	}
	f.err = err
	if c.flights[ek] == f {
		delete(c.flights, ek)
	}
	close(f.done)
	c.mu.Unlock()
}
