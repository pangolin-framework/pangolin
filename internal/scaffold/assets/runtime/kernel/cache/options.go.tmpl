package cache

import (
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

// Options configures host-level cache defaults, key prefixing, memory bounds,
// and distributed backend enforcement.
type Options struct {
	KeyPrefix          string
	DefaultTTL         time.Duration
	NegativeTTL        time.Duration
	MemoryCapacity     int
	NamespaceTTLs      map[string]time.Duration
	RequireDistributed bool
}

// DefaultOptions returns standard single-node-safe defaults for Options.
func DefaultOptions() Options {
	return Options{
		KeyPrefix:      "pg",
		DefaultTTL:     30 * time.Second,
		NegativeTTL:    5 * time.Second,
		MemoryCapacity: 10000,
	}
}

// Clone returns a deep copy of o (isolating NamespaceTTLs).
func (o Options) Clone() Options {
	out := o
	if o.NamespaceTTLs != nil {
		out.NamespaceTTLs = maps.Clone(o.NamespaceTTLs)
	}
	return out
}

// Validate checks prefix, TTLs, and memory capacity invariants.
func (o Options) Validate() error {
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
	return 30 * time.Second
}

// BindOptions overlays cache.* keys from r onto o and validates the result.
// Supported keys: cache.key_prefix, cache.default_ttl, cache.negative_ttl,
// cache.memory_capacity, cache.require_distributed.
func BindOptions(r config.Reader, o *Options) error {
	if o == nil {
		return fmt.Errorf("%w: nil options", ErrInvalid)
	}
	if r == nil {
		return o.Validate()
	}
	if v, ok := r.Lookup("cache.key_prefix"); ok {
		o.KeyPrefix = v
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
	return o.Validate()
}
