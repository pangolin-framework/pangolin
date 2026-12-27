package cache

import (
	"context"
	"time"
)

type nopStore struct{}

var (
	nopSingleton     = nopStore{}
	_            Store            = nopSingleton
	_            BackendDescriber = nopSingleton
)

// Nop returns a stateless no-op Store that always misses and never caches.
func Nop() Store { return nopSingleton }

func (nopStore) Backend() string { return "nop" }

func (nopStore) Get(ctx context.Context, k Key) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, ErrInvalid
	}
	if _, err := Encode("", k); err != nil {
		return nil, false, err
	}
	return nil, false, ctx.Err()
}

func (nopStore) Set(ctx context.Context, k Key, _ []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	if _, err := Encode("", k); err != nil {
		return err
	}
	return ctx.Err()
}

func (nopStore) Delete(ctx context.Context, k Key) error {
	if ctx == nil {
		return ErrInvalid
	}
	if _, err := Encode("", k); err != nil {
		return err
	}
	return ctx.Err()
}

func (nopStore) DeleteMany(ctx context.Context, keys ...Key) error {
	if ctx == nil {
		return ErrInvalid
	}
	for _, k := range keys {
		if _, err := Encode("", k); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (nopStore) GetMany(ctx context.Context, keys []Key) (map[Key][]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	for _, k := range keys {
		if _, err := Encode("", k); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return map[Key][]byte{}, nil
}

func (nopStore) SetMany(ctx context.Context, items []Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	for _, it := range items {
		if _, err := Encode("", it.Key); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (nopStore) Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, ErrInvalid
	}
	if _, err := Encode("", k); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return load(ctx)
}
