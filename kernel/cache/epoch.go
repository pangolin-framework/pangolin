package cache

import (
	"context"
	"crypto/rand"
	"time"
)

// LoadEpoch fetches an existing version/epoch stamp at verKey, or atomically
// initializes a new random token using SetNX (when supported by store) followed
// by Get so concurrent cold misses converge on the winning peer's value rather
// than overwriting each other's epoch.
func LoadEpoch(ctx context.Context, store Store, verKey Key, ttl time.Duration) (string, error) {
	if ctx == nil || IsNilStore(store) || ttl <= 0 {
		return "", ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, hit, err := store.Get(ctx, verKey)
	if err != nil {
		return "", err
	}
	if hit && len(raw) > 0 {
		return string(raw), nil
	}
	if nx, ok := store.(SetNXStore); ok {
		for range 2 {
			cand := []byte(rand.Text())
			created, nxErr := nx.SetNX(ctx, verKey, cand, ttl)
			if nxErr != nil {
				return "", nxErr
			}
			if created {
				return string(cand), nil
			}
			winner, wHit, gErr := store.Get(ctx, verKey)
			if gErr != nil {
				return "", gErr
			}
			if wHit && len(winner) > 0 {
				return string(winner), nil
			}
		}
	}
	loaded, err := store.Load(ctx, verKey, ttl, func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil {
		return "", err
	}
	if len(loaded) == 0 {
		return "", ErrInvalid
	}
	return string(loaded), nil
}
