package redis

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
)

var kernelEnvelopeMagic = []byte{'\x00', 'P', 'G', 'K', 'C', '2', '\x00', '\x01'}

const (
	kernelEnvelopeTokenLen  = 16
	kernelEnvelopeHeaderLen = 8 + kernelEnvelopeTokenLen + sha256.Size
)

func encodeKernelValue(payload []byte) []byte {
	out := make([]byte, kernelEnvelopeHeaderLen+len(payload))
	copy(out, kernelEnvelopeMagic)
	// A magic prefix alone is not a format discriminator for binary values.
	// Bind the random write token to the payload. This is a framing checksum,
	// not authentication. Legacy bytes without a valid frame stay opaque.
	body := out[len(kernelEnvelopeMagic)+sha256.Size:]
	_, _ = rand.Read(body[:kernelEnvelopeTokenLen])
	copy(body[kernelEnvelopeTokenLen:], payload)
	digest := sha256.Sum256(body)
	copy(out[len(kernelEnvelopeMagic):], digest[:])
	return out
}

func decodeKernelValue(raw []byte) []byte {
	if len(raw) >= kernelEnvelopeHeaderLen && bytes.Equal(raw[:len(kernelEnvelopeMagic)], kernelEnvelopeMagic) {
		body := raw[len(kernelEnvelopeMagic)+sha256.Size:]
		digest := sha256.Sum256(body)
		if bytes.Equal(raw[len(kernelEnvelopeMagic):len(kernelEnvelopeMagic)+sha256.Size], digest[:]) {
			return body[kernelEnvelopeTokenLen:]
		}
	}
	return raw
}

var scriptDeleteIfEqual = goredis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

type kFlight struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	value    []byte
	err      error
	panicked bool
	panicVal any
	fenced   bool
}

// KernelCache implements kernel/cache.Store and kernel/cache.SetNXStore on top
// of a go-redis UniversalClient using collision-free key encoding, pipelined
// batch operations, and ref-counted in-process singleflight coalescing with
// write/delete generation fencing (leader cancellation never poisons live waiters).
type KernelCache struct {
	client goredis.UniversalClient
	prefix string

	mu        sync.Mutex
	opGen     uint64
	flights   map[string]*kFlight
	active    map[string]int
	deleteGen map[string]uint64
	writeGen  map[string]uint64
}

var (
	_ kcache.Store            = (*KernelCache)(nil)
	_ kcache.SetNXStore       = (*KernelCache)(nil)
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
		client:    client,
		prefix:    prefix,
		flights:   make(map[string]*kFlight),
		active:    make(map[string]int),
		deleteGen: make(map[string]uint64),
		writeGen:  make(map[string]uint64),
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
	return decodeKernelValue(val), true, nil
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
	err = c.client.Set(ctx, ek, encodeKernelValue(value), ttl).Err()
	if err == nil {
		c.recordWrite(ek)
	}
	return err
}

// SetNX atomically sets k only if it does not already exist in Redis.
func (c *KernelCache) SetNX(ctx context.Context, k kcache.Key, value []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || ttl <= 0 {
		return false, kcache.ErrInvalid
	}
	ek, err := c.fullKey(k)
	if err != nil {
		return false, err
	}
	ok, err := c.client.SetNX(ctx, ek, encodeKernelValue(value), ttl).Result()
	if err != nil {
		return false, err
	}
	if ok {
		c.recordWrite(ek)
	}
	return ok, nil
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
		c.recordDelete(ek)
	}
	if len(encoded) == 1 {
		return c.client.Del(ctx, encoded[0]).Err()
	}
	pipe := c.client.Pipeline()
	for _, ek := range encoded {
		pipe.Del(ctx, ek)
	}
	_, err := pipe.Exec(ctx)
	return err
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
		out[keys[i]] = decodeKernelValue(val)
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
		pipe.Set(ctx, ek, encodeKernelValue(items[i].Value), ttl)
	}
	_, err := pipe.Exec(ctx)
	if err == nil {
		for _, ek := range encoded {
			c.recordWrite(ek)
		}
	}
	return err
}

func (c *KernelCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, kcache.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if val, hit, err := c.Get(ctx, k); err != nil || hit {
		return val, err
	}
	ek, err := c.fullKey(k)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	var (
		f      *kFlight
		leader bool
	)
	if existing := c.flights[ek]; existing != nil && !existing.fenced {
		f = existing
		f.waiters++
	} else {
		leader = true
		loadCtx, loadCancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &kFlight{
			done:    make(chan struct{}),
			cancel:  loadCancel,
			waiters: 1,
		}
		c.flights[ek] = f
		c.active[ek]++
		go c.runFlight(ek, f, loadCtx, load, ttl)
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		c.leaveFlight(ek, f)
		return nil, ctx.Err()
	case <-f.done:
		if leader && f.panicked {
			panic(f.panicVal)
		}
		if f.err != nil {
			return nil, f.err
		}
		return append([]byte(nil), f.value...), nil
	}
}

func (c *KernelCache) runFlight(ek string, f *kFlight, loadCtx context.Context, load func(context.Context) ([]byte, error), ttl time.Duration) {
	defer f.cancel()
	var (
		val      []byte
		err      error
		panicked bool
		panicVal any
	)
	func() {
		defer func() {
			if p := recover(); p != nil {
				panicked = true
				panicVal = p
				err = kcache.ErrInvalid
			}
		}()
		val, err = load(loadCtx)
		if err == nil {
			err = loadCtx.Err()
		}
	}()
	c.mu.Lock()
	shouldWrite := err == nil && !f.fenced && f.waiters > 0
	startGen := c.opGen
	c.mu.Unlock()
	if shouldWrite {
		wrapped := encodeKernelValue(val)
		if setOK, setErr := c.client.SetNX(loadCtx, ek, wrapped, ttl).Result(); setErr == nil && setOK {
			c.mu.Lock()
			delGen := c.deleteGen[ek]
			wrtGen := c.writeGen[ek]
			shouldDelete := delGen > startGen && delGen > wrtGen
			c.mu.Unlock()
			if shouldDelete {
				delCtx, delCancel := context.WithTimeout(context.WithoutCancel(loadCtx), 2*time.Second)
				_, _ = scriptDeleteIfEqual.Run(delCtx, c.client, []string{ek}, wrapped).Result()
				delCancel()
			}
		}
	}
	c.finishFlight(ek, f, val, err, panicked, panicVal)
}

func (c *KernelCache) leaveFlight(ek string, f *kFlight) {
	c.mu.Lock()
	f.waiters--
	shouldCancel := f.waiters == 0
	if shouldCancel && c.flights[ek] == f {
		delete(c.flights, ek)
	}
	cancel := f.cancel
	c.mu.Unlock()
	if shouldCancel && cancel != nil {
		cancel()
	}
}

func (c *KernelCache) fenceFlight(ek string) {
	c.mu.Lock()
	if f := c.flights[ek]; f != nil {
		f.fenced = true
	}
	c.mu.Unlock()
}

func (c *KernelCache) recordDelete(ek string) {
	c.mu.Lock()
	c.opGen++
	if c.active[ek] > 0 {
		c.deleteGen[ek] = c.opGen
	}
	if f := c.flights[ek]; f != nil {
		f.fenced = true
	}
	c.mu.Unlock()
}

func (c *KernelCache) recordWrite(ek string) {
	c.mu.Lock()
	c.opGen++
	if c.active[ek] > 0 {
		c.writeGen[ek] = c.opGen
	}
	if f := c.flights[ek]; f != nil {
		f.fenced = true
	}
	c.mu.Unlock()
}

func (c *KernelCache) finishFlight(ek string, f *kFlight, val []byte, err error, panicked bool, panicVal any) {
	c.mu.Lock()
	if err == nil {
		f.value = append([]byte(nil), val...)
	}
	f.err = err
	f.panicked = panicked
	f.panicVal = panicVal
	if c.flights[ek] == f {
		delete(c.flights, ek)
	}
	c.active[ek]--
	if c.active[ek] <= 0 {
		delete(c.active, ek)
		delete(c.deleteGen, ek)
		delete(c.writeGen, ek)
	}
	close(f.done)
	c.mu.Unlock()
}
