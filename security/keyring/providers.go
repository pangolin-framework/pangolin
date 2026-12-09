package keyring

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
)

// MemoryStore is a concurrency-safe in-memory Store suitable for tests,
// ephemeral single-process workloads, and composition previews.
type MemoryStore struct {
	mu   sync.RWMutex
	keys map[string][]Key // keyed by purpose
}

// NewMemoryStore creates an empty MemoryStore optionally seeded with initial keys.
func NewMemoryStore(initial ...Key) (*MemoryStore, error) {
	s := &MemoryStore{keys: map[string][]Key{}}
	for _, k := range initial {
		if err := ValidateKey(k); err != nil {
			return nil, err
		}
		for _, existing := range s.keys[k.Purpose] {
			if existing.ID == k.ID {
				return nil, fmt.Errorf("%w: duplicate key %q for purpose %q", ErrInvalid, k.ID, k.Purpose)
			}
			if existing.State == StateActive && k.State == StateActive {
				return nil, fmt.Errorf("%w: multiple active keys for purpose %q", ErrInvalid, k.Purpose)
			}
		}
		s.keys[k.Purpose] = append(s.keys[k.Purpose], k.Clone())
	}
	return s, nil
}

func (s *MemoryStore) Active(ctx context.Context, purpose string) (Key, error) {
	if ctx == nil {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.keys[purpose] {
		if k.State == StateActive {
			return k.Clone(), nil
		}
	}
	return Key{}, ErrKeyNotFound
}

func (s *MemoryStore) Get(ctx context.Context, purpose, keyID string) (Key, error) {
	if ctx == nil {
		return Key{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.keys[purpose] {
		if k.ID == keyID {
			return k.Clone(), nil
		}
	}
	return Key{}, ErrKeyNotFound
}

func (s *MemoryStore) List(ctx context.Context, purpose string) ([]KeyMetadata, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.keys[purpose]
	out := make([]KeyMetadata, len(list))
	for i, k := range list {
		out[i] = k.Metadata()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *MemoryStore) PutIfNoActive(ctx context.Context, key Key) (Key, bool, error) {
	if ctx == nil {
		return Key{}, false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Key{}, false, err
	}
	if err := ValidateKey(key); err != nil {
		return Key{}, false, err
	}
	if key.State != StateActive {
		return Key{}, false, fmt.Errorf("%w: PutIfNoActive requires active key", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.keys[key.Purpose] {
		if existing.State == StateActive {
			return existing.Clone(), false, nil
		}
	}
	for _, existing := range s.keys[key.Purpose] {
		if existing.ID == key.ID {
			return Key{}, false, fmt.Errorf("%w: duplicate key id %q", ErrInvalid, key.ID)
		}
	}
	stored := key.Clone()
	s.keys[key.Purpose] = append(s.keys[key.Purpose], stored)
	return stored.Clone(), true, nil
}

func (s *MemoryStore) Rotate(ctx context.Context, next Key) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateKey(next); err != nil {
		return err
	}
	if next.State != StateActive {
		return fmt.Errorf("%w: Rotate requires active next key", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.keys[next.Purpose]
	for _, existing := range list {
		if existing.ID == next.ID {
			return fmt.Errorf("%w: duplicate key id %q", ErrInvalid, next.ID)
		}
	}
	for i := range list {
		if list[i].State == StateActive {
			list[i].State = StateRetiring
		}
	}
	s.keys[next.Purpose] = append(list, next.Clone())
	return nil
}

func (s *MemoryStore) Revoke(ctx context.Context, purpose, keyID string) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.keys[purpose]
	for i := range list {
		if list[i].ID == keyID {
			list[i].State = StateRevoked
			return nil
		}
	}
	return ErrKeyNotFound
}

// StaticStore is a read-only Store backed by explicitly configured keys
// (for example loaded from environment variables or a secret manager at startup).
type StaticStore struct {
	inner *MemoryStore
}

// NewStaticStore builds a read-only Store from keys.
func NewStaticStore(keys ...Key) (*StaticStore, error) {
	inner, err := NewMemoryStore(keys...)
	if err != nil {
		return nil, err
	}
	return &StaticStore{inner: inner}, nil
}

func (s *StaticStore) Active(ctx context.Context, purpose string) (Key, error) {
	return s.inner.Active(ctx, purpose)
}

func (s *StaticStore) Get(ctx context.Context, purpose, keyID string) (Key, error) {
	return s.inner.Get(ctx, purpose, keyID)
}

func (s *StaticStore) List(ctx context.Context, purpose string) ([]KeyMetadata, error) {
	return s.inner.List(ctx, purpose)
}

func (s *StaticStore) PutIfNoActive(ctx context.Context, key Key) (Key, bool, error) {
	if k, err := s.inner.Active(ctx, key.Purpose); err == nil {
		return k, false, nil
	}
	return Key{}, false, ErrReadOnly
}

func (s *StaticStore) Rotate(context.Context, Key) error            { return ErrReadOnly }
func (s *StaticStore) Revoke(context.Context, string, string) error { return ErrReadOnly }

// ConfigKeySpec declares one key entry to load from a config.Reader (such as
// environment variables or secret files).
type ConfigKeySpec struct {
	ConfigKey string
	KeyID     string
	Purpose   string
	Algorithm Algorithm
	State     State
}

// LoadStaticStoreFromConfig reads configured key material (prefixed with
// "base64:", "hex:", or raw base64url/std base64) from r and returns a read-only
// StaticStore. Missing required keys fail closed with ErrKeyNotFound.
func LoadStaticStoreFromConfig(r config.Reader, specs ...ConfigKeySpec) (*StaticStore, error) {
	return LoadStaticStoreFromConfigWithClock(r, nil, specs...)
}

// LoadStaticStoreFromConfigWithClock behaves like LoadStaticStoreFromConfig
// using clk for key CreatedAt timestamps (nil defaults to clock.System()).
func LoadStaticStoreFromConfigWithClock(r config.Reader, clk clock.Clock, specs ...ConfigKeySpec) (*StaticStore, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil config.Reader", ErrInvalid)
	}
	now := clock.Effective(clk).Now().UTC()
	keys := make([]Key, 0, len(specs))
	for _, spec := range specs {
		rawStr, ok := r.Lookup(spec.ConfigKey)
		if !ok || strings.TrimSpace(rawStr) == "" {
			return nil, fmt.Errorf("%w: missing key config %q", ErrKeyNotFound, spec.ConfigKey)
		}
		material, err := DecodeKeyMaterial(rawStr)
		if err != nil {
			return nil, fmt.Errorf("%w: config %q: %v", ErrInvalid, spec.ConfigKey, err)
		}
		state := spec.State
		if state == "" {
			state = StateActive
		}
		kid := spec.KeyID
		if strings.TrimSpace(kid) == "" {
			kid = spec.ConfigKey
		}
		keys = append(keys, Key{
			ID:        kid,
			Purpose:   spec.Purpose,
			Algorithm: spec.Algorithm,
			State:     state,
			CreatedAt: now,
			Material:  NewSecretBytes(material),
		})
	}
	return NewStaticStore(keys...)
}

// DecodeKeyMaterial parses key bytes encoded as "hex:<hex>", "base64:<std-or-url-b64>",
// or unprefixed standard/raw URL base64.
func DecodeKeyMaterial(encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty encoded key material", ErrInvalid)
	}
	if strings.HasPrefix(trimmed, "hex:") {
		b, err := hex.DecodeString(strings.TrimPrefix(trimmed, "hex:"))
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("%w: invalid hex key material", ErrInvalid)
		}
		return b, nil
	}
	trimmed = strings.TrimPrefix(trimmed, "base64:")
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
	} {
		if b, err := enc.DecodeString(trimmed); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	return nil, fmt.Errorf("%w: invalid base64 key material", ErrInvalid)
}

var (
	_ Store = (*MemoryStore)(nil)
	_ Store = (*StaticStore)(nil)
)
