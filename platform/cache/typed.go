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

// Typed provides a type-safe generic view over any backend Store with
// singleflight stampede protection and batch operations.
type Typed[T any] struct {
	store Store
	codec Codec[T]
}

// NewTyped wraps store with codec (defaulting to JSONCodec[T] when omitted).
func NewTyped[T any](store Store, codecs ...Codec[T]) (*Typed[T], error) {
	if store == nil || len(codecs) > 1 || (len(codecs) == 1 && codecs[0] == nil) {
		return nil, ErrInvalid
	}
	var c Codec[T] = JSONCodec[T]{}
	if len(codecs) == 1 {
		c = codecs[0]
	}
	return &Typed[T]{store: store, codec: c}, nil
}

func (t *Typed[T]) Get(ctx context.Context, r Resource) (T, bool, error) {
	var zero T
	raw, ok, err := t.store.Get(ctx, r)
	if err != nil || !ok {
		return zero, false, err
	}
	v, err := t.codec.Unmarshal(raw)
	if err != nil {
		return zero, false, fmt.Errorf("%w: unmarshal: %v", ErrInvalid, err)
	}
	return v, true, nil
}

func (t *Typed[T]) Set(ctx context.Context, r Resource, value T, ttl time.Duration) error {
	raw, err := t.codec.Marshal(value)
	if err != nil {
		return fmt.Errorf("%w: marshal: %v", ErrInvalid, err)
	}
	return t.store.Set(ctx, r, raw, ttl)
}

func (t *Typed[T]) Delete(ctx context.Context, r Resource) error {
	return t.store.Delete(ctx, r)
}

func (t *Typed[T]) GetMany(ctx context.Context, resources []Resource) (map[Resource]T, error) {
	rawMap, err := t.store.GetMany(ctx, resources)
	if err != nil {
		return nil, err
	}
	out := make(map[Resource]T, len(rawMap))
	for r, raw := range rawMap {
		v, err := t.codec.Unmarshal(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: unmarshal %s/%s/%s: %v", ErrInvalid, r.Module, r.Kind, r.ID, err)
		}
		out[r] = v
	}
	return out, nil
}

func (t *Typed[T]) SetMany(ctx context.Context, values map[Resource]T, ttl time.Duration) error {
	items := make([]Item, 0, len(values))
	for r, v := range values {
		raw, err := t.codec.Marshal(v)
		if err != nil {
			return fmt.Errorf("%w: marshal %s/%s/%s: %v", ErrInvalid, r.Module, r.Kind, r.ID, err)
		}
		items = append(items, Item{Resource: r, Value: raw})
	}
	return t.store.SetMany(ctx, items, ttl)
}

// Load fetches the cached typed value or coalesces concurrent misses through
// Store.Load, preventing cache stampedes.
func (t *Typed[T]) Load(ctx context.Context, r Resource, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	var zero T
	if load == nil || ttl <= 0 {
		return zero, ErrInvalid
	}
	raw, err := t.store.Load(ctx, r, ttl, func(loadCtx context.Context) ([]byte, error) {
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
