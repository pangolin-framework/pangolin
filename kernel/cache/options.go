package cache

import (
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

const (
	defaultKeyPrefix      = "pg"
	defaultTTL            = 30 * time.Second
	defaultNegativeTTL    = 5 * time.Second
	defaultMemoryCapacity = 10000
	defaultMinEpochTTL    = 5 * time.Minute
	maxDuration           = time.Duration(1<<63 - 1)
)

// Options configures host-level cache defaults, key prefixing, memory bounds,
// epoch stamp minimums (consumed by callers via o.EffectiveEpochTTL; it does
// not automatically override independently constructed module cache instances),
// and distributed backend enforcement.
type Options struct {
	KeyPrefix          string
	DisableKeyPrefix   bool
	DefaultTTL         time.Duration
	NegativeTTL        time.Duration
	MinEpochTTL        time.Duration
	MemoryCapacity     int
	NamespaceTTLs      map[string]time.Duration
	RequireDistributed bool
}

// DefaultOptions returns standard single-node-safe defaults for Options.
func DefaultOptions() Options {
	return Options{
		KeyPrefix:      defaultKeyPrefix,
		DefaultTTL:     defaultTTL,
		NegativeTTL:    defaultNegativeTTL,
		MinEpochTTL:    defaultMinEpochTTL,
		MemoryCapacity: defaultMemoryCapacity,
	}
}

// EffectiveEpochTTL returns explicitEpochTTL when positive; otherwise it
// computes an overflow-safe max(posTTL*4, 5m) floor. Callers with a custom
// Options.MinEpochTTL should use (Options).EffectiveEpochTTL instead.
func EffectiveEpochTTL(posTTL, explicitEpochTTL time.Duration) time.Duration {
	return effectiveEpochTTL(posTTL, explicitEpochTTL, defaultMinEpochTTL)
}

// EffectiveEpochTTL returns explicitEpochTTL when positive; otherwise it
// computes an overflow-safe max(posTTL*4, floor), where floor is o.MinEpochTTL
// when positive or 5m otherwise. This helper does not automatically override
// independently constructed module cache instances.
func (o Options) EffectiveEpochTTL(posTTL, explicitEpochTTL time.Duration) time.Duration {
	return effectiveEpochTTL(posTTL, explicitEpochTTL, o.MinEpochTTL)
}

func effectiveEpochTTL(posTTL, explicitEpochTTL, minFloor time.Duration) time.Duration {
	if explicitEpochTTL > 0 {
		return explicitEpochTTL
	}
	if minFloor <= 0 {
		minFloor = defaultMinEpochTTL
	}
	if posTTL <= 0 {
		return minFloor
	}
	if posTTL > maxDuration/4 {
		return maxDuration
	}
	if posTTL*4 > minFloor {
		return posTTL * 4
	}
	return minFloor
}

// Clone returns a deep copy of o (isolating NamespaceTTLs).
func (o Options) Clone() Options {
	out := o
	if o.NamespaceTTLs != nil {
		out.NamespaceTTLs = maps.Clone(o.NamespaceTTLs)
	}
	return out
}

// Normalize rejects negative values and conflicting prefix flags, fills zero
// fields with DefaultOptions values (preserving an empty KeyPrefix only when
// DisableKeyPrefix is true), deep-copies NamespaceTTLs, and validates.
func (o Options) Normalize() (Options, error) {
	if o.DisableKeyPrefix && o.KeyPrefix != "" {
		return Options{}, fmt.Errorf("%w: key_prefix must be empty when DisableKeyPrefix is true", ErrInvalid)
	}
	if o.DefaultTTL < 0 {
		return Options{}, fmt.Errorf("%w: default_ttl must not be negative", ErrInvalid)
	}
	if o.NegativeTTL < 0 {
		return Options{}, fmt.Errorf("%w: negative_ttl must not be negative", ErrInvalid)
	}
	if o.MinEpochTTL < 0 {
		return Options{}, fmt.Errorf("%w: min_epoch_ttl must not be negative", ErrInvalid)
	}
	if o.MemoryCapacity < 0 {
		return Options{}, fmt.Errorf("%w: memory_capacity must not be negative", ErrInvalid)
	}
	out := o.Clone()
	if out.KeyPrefix == "" && !out.DisableKeyPrefix {
		out.KeyPrefix = defaultKeyPrefix
	}
	if out.DefaultTTL == 0 {
		out.DefaultTTL = defaultTTL
	}
	if out.NegativeTTL == 0 {
		out.NegativeTTL = defaultNegativeTTL
	}
	if out.MinEpochTTL == 0 {
		out.MinEpochTTL = defaultMinEpochTTL
	}
	if out.MemoryCapacity == 0 {
		out.MemoryCapacity = defaultMemoryCapacity
	}
	if err := out.Validate(); err != nil {
		return Options{}, err
	}
	return out, nil
}

// Validate checks prefix, TTLs, and memory capacity invariants.
func (o Options) Validate() error {
	if o.DisableKeyPrefix && o.KeyPrefix != "" {
		return fmt.Errorf("%w: key_prefix must be empty when DisableKeyPrefix is true", ErrInvalid)
	}
	if o.KeyPrefix != "" {
		if err := validateSegment(o.KeyPrefix); err != nil {
			return fmt.Errorf("%w: key prefix", err)
		}
	}
	if o.DefaultTTL <= 0 {
		return fmt.Errorf("%w: default_ttl must be positive", ErrInvalid)
	}
	if o.NegativeTTL <= 0 {
		return fmt.Errorf("%w: negative_ttl must be positive", ErrInvalid)
	}
	if o.MinEpochTTL < 0 {
		return fmt.Errorf("%w: min_epoch_ttl must not be negative", ErrInvalid)
	}
	if o.MemoryCapacity < 1 {
		return fmt.Errorf("%w: memory_capacity must be >= 1", ErrInvalid)
	}
	for ns, ttl := range o.NamespaceTTLs {
		if err := validateSegment(ns); err != nil {
			return fmt.Errorf("%w: namespace ttl key %q", err, ns)
		}
		if ttl <= 0 {
			return fmt.Errorf("%w: namespace ttl for %q must be positive", ErrInvalid, ns)
		}
	}
	return nil
}

// TTLFor returns the configured TTL for namespace, falling back to fallback (if
// positive), then DefaultTTL, then 30s.
func (o Options) TTLFor(namespace string, fallback time.Duration) time.Duration {
	if d, ok := o.NamespaceTTLs[namespace]; ok && d > 0 {
		return d
	}
	if fallback > 0 {
		return fallback
	}
	if o.DefaultTTL > 0 {
		return o.DefaultTTL
	}
	return defaultTTL
}

// BindOptions overlays cache.* keys from r onto o, normalizes defaults, and
// validates the result. Supported keys: cache.key_prefix, cache.default_ttl,
// cache.negative_ttl, cache.min_epoch_ttl, cache.memory_capacity,
// cache.require_distributed.
func BindOptions(r config.Reader, o *Options) error {
	if o == nil {
		return fmt.Errorf("%w: nil options", ErrInvalid)
	}
	if r != nil {
		if v, ok := r.Lookup("cache.key_prefix"); ok {
			o.KeyPrefix = v
			o.DisableKeyPrefix = (v == "")
		}
		if v, ok := r.Lookup("cache.default_ttl"); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return fmt.Errorf("%w: invalid cache.default_ttl", ErrInvalid)
			}
			o.DefaultTTL = d
		}
		if v, ok := r.Lookup("cache.negative_ttl"); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return fmt.Errorf("%w: invalid cache.negative_ttl", ErrInvalid)
			}
			o.NegativeTTL = d
		}
		if v, ok := r.Lookup("cache.min_epoch_ttl"); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return fmt.Errorf("%w: invalid cache.min_epoch_ttl", ErrInvalid)
			}
			o.MinEpochTTL = d
		}
		if v, ok := r.Lookup("cache.memory_capacity"); ok && v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("%w: invalid cache.memory_capacity", ErrInvalid)
			}
			o.MemoryCapacity = n
		}
		if v, ok := r.Lookup("cache.require_distributed"); ok && v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%w: invalid cache.require_distributed", ErrInvalid)
			}
			o.RequireDistributed = b
		}
	}
	norm, err := o.Normalize()
	if err != nil {
		return err
	}
	*o = norm
	return nil
}
