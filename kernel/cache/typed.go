package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Codec encodes and decodes typed values stored in a Typed cache.
type Codec[T any] interface {
	Marshal(T) ([]byte, error)
	Unmarshal([]byte) (T, error)
}

// JSONCodec is the default Codec[T] using encoding/json.
type JSONCodec[T any] struct{}

func (JSONCodec[T]) Marshal(v T) ([]byte, error) {
	return json.Marshal(v)
}

func (JSONCodec[T]) Unmarshal(raw []byte) (T, error) {
	var zero T
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return zero, err
	}
	return v, nil
}

// Entry wraps a cached value with an explicit Found flag so callers can
// distinguish a cached negative result (not found) from a cache miss.
type Entry[T any] struct {
	Found bool `json:"f"`
	Value T    `json:"v"`
}

// Typed provides a type-safe generic wrapper over any Store.
type Typed[T any] struct {
	store Store
	codec Codec[T]
}

// NewTyped wraps store with an optional codec (defaulting to JSONCodec[T]).
func NewTyped[T any](store Store, codecs ...Codec[T]) (*Typed[T], error) {
	if IsNilStore(store) || len(codecs) > 1 || (len(codecs) == 1 && codecs[0] == nil) {
		return nil, ErrInvalid
	}
	var c Codec[T] = JSONCodec[T]{}
	if len(codecs) == 1 {
		c = codecs[0]
	}
	return &Typed[T]{store: store, codec: c}, nil
}

func (t *Typed[T]) Get(ctx context.Context, k Key) (T, bool, error) {
	var zero T
	raw, ok, err := t.store.Get(ctx, k)
	if err != nil || !ok {
		return zero, false, err
	}
	v, err := t.codec.Unmarshal(raw)
	if err != nil {
		return zero, false, fmt.Errorf("%w: unmarshal: %v", ErrInvalid, err)
	}
	return v, true, nil
}

func (t *Typed[T]) Set(ctx context.Context, k Key, value T, ttl time.Duration) error {
	raw, err := t.codec.Marshal(value)
	if err != nil {
		return fmt.Errorf("%w: marshal: %v", ErrInvalid, err)
	}
	return t.store.Set(ctx, k, raw, ttl)
}

func (t *Typed[T]) Delete(ctx context.Context, k Key) error {
	return t.store.Delete(ctx, k)
}

func (t *Typed[T]) DeleteMany(ctx context.Context, keys ...Key) error {
	return t.store.DeleteMany(ctx, keys...)
}

func (t *Typed[T]) GetMany(ctx context.Context, keys []Key) (map[Key]T, error) {
	rawMap, err := t.store.GetMany(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make(map[Key]T, len(rawMap))
	for k, raw := range rawMap {
		v, err := t.codec.Unmarshal(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: unmarshal %s/%s: %v", ErrInvalid, k.Namespace, k.Kind, err)
		}
		out[k] = v
	}
	return out, nil
}

func (t *Typed[T]) SetMany(ctx context.Context, values map[Key]T, ttl time.Duration) error {
	items := make([]Item, 0, len(values))
	for k, v := range values {
		raw, err := t.codec.Marshal(v)
		if err != nil {
			return fmt.Errorf("%w: marshal %s/%s: %v", ErrInvalid, k.Namespace, k.Kind, err)
		}
		items = append(items, Item{Key: k, Value: raw})
	}
	return t.store.SetMany(ctx, items, ttl)
}

// Load fetches the cached typed value or coalesces concurrent misses via Store.Load.
func (t *Typed[T]) Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	var zero T
	if load == nil || ttl <= 0 {
		return zero, ErrInvalid
	}
	raw, err := t.store.Load(ctx, k, ttl, func(loadCtx context.Context) ([]byte, error) {
		val, err := load(loadCtx)
		if err != nil {
			return nil, err
		}
		encoded, err := t.codec.Marshal(val)
		if err != nil {
			return nil, errors.Join(ErrInvalid, err)
		}
		return encoded, nil
	})
	if err != nil {
		return zero, err
	}
	v, err := t.codec.Unmarshal(raw)
	if err != nil {
		return zero, fmt.Errorf("%w: unmarshal: %v", ErrInvalid, err)
	}
	return v, nil
}
