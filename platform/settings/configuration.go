package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

// ConfigurationProvider implements the standard Config layer, the lowest
// priority above Default. It uses an exact Settings:+name lookup with the
// existing flatmap; configuration text becomes a JSON string unless a converter
// is explicitly registered. Config is distinct from the mutable Global layer:
// values never store through the empty-Layer Global address, and every
// converted value is appended after the base snapshot so Global overrides
// Config.
type ConfigurationProvider struct {
	base           Provider
	configuration  config.Reader
	converters     map[string]func(string) (json.RawMessage, error)
	lockConfigured bool
	lockedKeys     map[string]bool
}
type conversionError struct{ cause error }

func (e conversionError) Error() string { return "SETTING_CONFIGURATION_INVALID" }
func (e conversionError) Unwrap() error { return e.cause }

// WithConfiguration attaches the standard Config layer below Global and above
// Default. Use this when startup config supplies an overridable deployment
// default for adjustable policies (e.g., upload size 50 MiB, scan timeout 120s).
func WithConfiguration(base Provider, configuration config.Reader, converters map[string]func(string) (json.RawMessage, error)) (*ConfigurationProvider, error) {
	if base == nil || configuration == nil {
		return nil, ErrInvalid
	}
	p := &ConfigurationProvider{base: base, configuration: configuration, converters: map[string]func(string) (json.RawMessage, error){}}
	for key, convert := range converters {
		if key == "" || convert == nil {
			return nil, ErrInvalid
		}
		p.converters[key] = convert
	}
	return p, nil
}

// WithLockedConfiguration behaves like WithConfiguration while marking
// configured keys as locked so runtime mutable layers cannot override them and
// Update/Delete calls return ErrLocked. When lockKeys is empty, every key
// present under Settings:<key> in configuration is locked; otherwise only the
// named keys are locked.
//
// Design note for developers and AI agents: reserve locking for deployment
// invariants or explicit operator kill-switches. Do NOT lock adjustable
// administrative policies (such as upload size 50 MiB or scan timeout 120s)
// unless ops intentionally forbids changing them at runtime.
func WithLockedConfiguration(base Provider, configuration config.Reader, converters map[string]func(string) (json.RawMessage, error), lockKeys ...string) (*ConfigurationProvider, error) {
	p, err := WithConfiguration(base, configuration, converters)
	if err != nil {
		return nil, err
	}
	if len(lockKeys) == 0 {
		p.lockConfigured = true
	} else {
		p.lockedKeys = make(map[string]bool, len(lockKeys))
		for _, k := range lockKeys {
			if k == "" {
				return nil, ErrInvalid
			}
			p.lockedKeys[k] = true
		}
	}
	return p, nil
}

// IsLocked reports whether key is locked by configuration.
func (p *ConfigurationProvider) IsLocked(key string) bool {
	if p == nil || key == "" {
		return false
	}
	if p.lockedKeys[key] {
		return true
	}
	if p.lockConfigured {
		_, found := p.configuration.Lookup("Settings:" + key)
		return found
	}
	return false
}

// ConfigDigest computes a deterministic in-memory digest of the startup
// configuration value and lock state for key without touching the backing DB.
func (p *ConfigurationProvider) ConfigDigest(key string) (string, bool, error) {
	if p == nil {
		return "none", false, nil
	}
	baseDigest := ""
	baseLocked := false
	if cd, ok := p.base.(ConfigDigester); ok {
		var err error
		baseDigest, baseLocked, err = cd.ConfigDigest(key)
		if err != nil {
			return "", false, err
		}
	}
	rawVal, found := p.configuration.Lookup("Settings:" + key)
	locked := baseLocked || p.IsLocked(key)
	stamp, _ := json.Marshal([]any{baseDigest, found, rawVal, locked})
	sum := sha256.Sum256(stamp)
	return fmt.Sprintf("%x", sum[:8]), locked, nil
}

func (p *ConfigurationProvider) readConfig(key string) (json.RawMessage, bool, string, error) {
	value, found := p.configuration.Lookup("Settings:" + key)
	if !found {
		return nil, false, "", nil
	}
	var (
		encoded json.RawMessage
		err     error
	)
	if convert := p.converters[key]; convert != nil {
		encoded, err = convert(value)
	} else {
		encoded, err = json.Marshal(value)
	}
	if err != nil {
		return nil, true, value, conversionError{err}
	}
	if !json.Valid(encoded) {
		return nil, true, value, ErrInvalid
	}
	return append(json.RawMessage(nil), encoded...), true, value, nil
}

func (p *ConfigurationProvider) supportsDetailed() bool {
	if p == nil {
		return false
	}
	dp, ok := p.base.(DetailedProvider)
	if !ok {
		return false
	}
	if dc, ok := dp.(detailedCapable); ok {
		return dc.supportsDetailed()
	}
	return true
}

func (p *ConfigurationProvider) Read(ctx context.Context, layers []Layer, key string) (Snapshot, error) {
	snapshot, err := p.base.Read(ctx, layers, key)
	if err != nil {
		return Snapshot{}, err
	}
	locked := p.IsLocked(key)
	// The Config layer participates whenever the standard order consults the
	// Global address, OR when the key is locked by WithLockedConfiguration
	// (enforcing configuration locks even on Inherit: false settings).
	if !slices.Contains(layers, Layer{}) && !locked {
		return snapshot, nil
	}
	encoded, found, rawVal, err := p.readConfig(key)
	stamp, _ := json.Marshal([]any{snapshot.Revision, found, rawVal, locked})
	snapshot.Revision = fmt.Sprintf("%x", sha256.Sum256(stamp))
	if err != nil {
		return Snapshot{}, err
	}
	if !found {
		return snapshot, nil
	}
	if locked {
		snapshot.Values = append([]json.RawMessage{encoded}, snapshot.Values...)
	} else {
		snapshot.Values = append(snapshot.Values, encoded)
	}
	return snapshot, nil
}

// ReadDetailed implements DetailedProvider so Service.Inspect can render the
// exact Config layer value and Locked flag alongside mutable layers.
func (p *ConfigurationProvider) ReadDetailed(ctx context.Context, layers []Layer, key string) (DetailedSnapshot, error) {
	var ds DetailedSnapshot
	if dp, ok := p.base.(DetailedProvider); ok {
		var err error
		ds, err = dp.ReadDetailed(ctx, layers, key)
		if err != nil {
			return DetailedSnapshot{}, err
		}
	} else {
		snap, err := p.base.Read(ctx, layers, key)
		if err != nil {
			return DetailedSnapshot{}, err
		}
		byLayer := make(map[Layer]json.RawMessage, len(snap.Values))
		for i, v := range snap.Values {
			if i < len(layers) {
				byLayer[layers[i]] = append(json.RawMessage(nil), v...)
			}
		}
		ds = DetailedSnapshot{
			Version:  snap.Version,
			Revision: snap.Revision,
			ByLayer:  byLayer,
		}
	}
	locked := ds.Locked || p.IsLocked(key)
	if !slices.Contains(layers, Layer{}) && !locked {
		return ds, nil
	}
	encoded, found, rawVal, err := p.readConfig(key)
	stamp, _ := json.Marshal([]any{ds.Revision, found, rawVal, locked})
	ds.Revision = fmt.Sprintf("%x", sha256.Sum256(stamp))
	ds.Locked = locked
	if err != nil {
		return DetailedSnapshot{}, err
	}
	if found {
		ds.ConfigFound = true
		ds.ConfigValue = encoded
	}
	return ds, nil
}

// Put delegates unchanged to the base provider unless key is locked by
// configuration, in which case Put fails closed with ErrLocked.
func (p *ConfigurationProvider) Put(ctx context.Context, layer Layer, key string, value json.RawMessage) (uint64, error) {
	if p.IsLocked(key) {
		return 0, ErrLocked
	}
	w, ok := p.base.(interface {
		Put(context.Context, Layer, string, json.RawMessage) (uint64, error)
	})
	if !ok {
		return 0, ErrInvalid
	}
	return w.Put(ctx, layer, key, value)
}

// Delete delegates to the base provider unless key is locked by configuration.
func (p *ConfigurationProvider) Delete(ctx context.Context, layer Layer, key string) (uint64, error) {
	if p.IsLocked(key) {
		return 0, ErrLocked
	}
	d, ok := p.base.(DeleteProvider)
	if !ok {
		return 0, ErrInvalid
	}
	return d.Delete(ctx, layer, key)
}
