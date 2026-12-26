package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// PermissionRead authorizes listing and inspecting settings.
	PermissionRead = "settings.read"
	// PermissionWrite authorizes mutating settings at the current scope layer.
	PermissionWrite = "settings.write"
	// PermissionWriteGlobal authorizes mutating settings at the application Global layer.
	PermissionWriteGlobal = "settings.write.global"
	// PermissionWriteUser authorizes mutating the caller's own User layer setting.
	PermissionWriteUser = "settings.write.user"
)

// RedactedValue is returned in inspection/management responses for Encrypted settings.
var RedactedValue = json.RawMessage(`"[REDACTED]"`)

// RegisterPermissions registers the standard settings management permissions
// into a policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "settings",
		DisplayName: "Settings",
		Description: "Read and manage scoped application settings.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionRead,
		Group:       "settings",
		DisplayName: "Read Settings",
		Description: "Inspect setting values and resolution chains.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionWrite,
		Group:       "settings",
		Parent:      PermissionRead,
		DisplayName: "Write Scope Settings",
		Description: "Update or reset settings for the active scope.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionWriteGlobal,
		Group:       "settings",
		Parent:      PermissionWrite,
		DisplayName: "Write Global Settings",
		Description: "Update or reset application-wide global settings.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionWriteUser,
		Group:       "settings",
		Parent:      PermissionRead,
		DisplayName: "Write User Settings",
		Description: "Update or reset the caller's own user-layer settings.",
	})
	return nil
}

// DetailedSnapshot carries exact per-layer values plus optional Config value
// and configuration lock state so Service can decrypt with layer-bound AAD and
// produce full resolution Chain inspections.
type DetailedSnapshot struct {
	Version     uint64
	ByLayer     map[Layer]json.RawMessage
	ConfigFound bool
	ConfigValue json.RawMessage
	Locked      bool
	Revision    string
}

// DetailedProvider is an optional Provider extension implemented by
// MemoryProvider, ConfigurationProvider, and database.Store.
type DetailedProvider interface {
	Provider
	ReadDetailed(ctx context.Context, layers []Layer, key string) (DetailedSnapshot, error)
}

// WritableProvider is the multi-key read/write/delete surface exposed inside an
// AtomicProvider transaction.
type WritableProvider interface {
	DetailedProvider
	DeleteProvider
	Put(ctx context.Context, l Layer, key string, value json.RawMessage) (uint64, error)
}

// AtomicProvider is an optional extension implemented by transactional settings
// backends (settings/database.Store and MemoryProvider) to execute multi-key
// read-modify-write sequences atomically under serialization.
type AtomicProvider interface {
	RunAtomic(ctx context.Context, fn func(tx WritableProvider) error) error
}

// DeleteProvider is an optional Provider extension supporting deleting/resetting
// a stored value at one exact Layer.
type DeleteProvider interface {
	Delete(ctx context.Context, layer Layer, key string) (uint64, error)
}

// LockChecker is an optional Provider extension reporting whether a key is
// locked against runtime mutations.
type LockChecker interface {
	IsLocked(key string) bool
}

// ServiceOption configures optional v0.3.0 capabilities on Service.
type ServiceOption func(*Service) error

// WithDefinitions adds setting definitions to Service.
func WithDefinitions(defs ...Definition) ServiceOption {
	return func(s *Service) error {
		for _, d := range defs {
			if d.Key == "" || validateDefinitionValue(d, d.Default) != nil {
				return ErrInvalid
			}
			if _, exists := s.definitions[d.Key]; exists {
				return ErrInvalid
			}
			d.Default = append(json.RawMessage(nil), d.Default...)
			s.definitions[d.Key] = d
		}
		return nil
	}
}

// WithEncryptor configures the EnvelopeEncryptor (e.g. keyring.AESGCMEncryptor)
// used to encrypt/decrypt Definition.Encrypted settings at rest.
func WithEncryptor(enc keyring.EnvelopeEncryptor, purpose string) ServiceOption {
	return func(s *Service) error {
		if enc == nil {
			return ErrInvalid
		}
		if strings.TrimSpace(purpose) == "" {
			purpose = keyring.PurposeSettingsEncryption
		}
		s.encryptor = enc
		s.encryptionPurpose = purpose
		return nil
	}
}

// WithLockedKeys explicitly marks setting keys as locked against runtime writes
// (returning ErrLocked on Update/Delete) while continuing to resolve whatever
// value is already stored. Unlike WithLockedConfiguration, this does not pin
// the key to startup Config. Do NOT lock adjustable administrative policies
// (e.g., upload size 50 MiB, scan timeout 120s) unless runtime tuning is
// intentionally forbidden.
func WithLockedKeys(keys ...string) ServiceOption {
	return func(s *Service) error {
		for _, k := range keys {
			if strings.TrimSpace(k) == "" {
				return ErrInvalid
			}
			s.lockedKeys[k] = true
		}
		return nil
	}
}

// WithReloadListener registers a callback fired on local mutations and cross-node
// HandleChange / Reload notifications.
func WithReloadListener(fn func(context.Context, Change)) ServiceOption {
	return func(s *Service) error {
		if fn == nil {
			return ErrInvalid
		}
		s.reloadListeners = append(s.reloadListeners, fn)
		return nil
	}
}

// NewWithOptions constructs a Service with functional options (definitions,
// EnvelopeEncryptor for secret settings, locked keys, and reload listeners).
func NewWithOptions(provider Provider, c Cache, ancestry Ancestry, ttl time.Duration, opts ...ServiceOption) (*Service, error) {
	s, err := New(provider, c, ancestry, ttl)
	if err != nil {
		return nil, err
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// OnReload registers an additional reload listener after construction.
func (s *Service) OnReload(fn func(context.Context, Change)) {
	if s == nil || fn == nil {
		return
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.reloadListeners = append(s.reloadListeners, fn)
}

func (s *Service) notifyReload(ctx context.Context, ch Change) {
	s.reloadMu.RLock()
	listeners := make([]func(context.Context, Change), len(s.reloadListeners))
	copy(listeners, s.reloadListeners)
	s.reloadMu.RUnlock()
	for _, fn := range listeners {
		fn(ctx, ch)
	}
}

// HandleChange processes a cross-node setting change notification by evicting
// the local cache entry and invoking registered reload listeners.
func (s *Service) HandleChange(ctx context.Context, ch Change) error {
	if s == nil || ctx == nil || ch.Key == "" {
		return ErrInvalid
	}
	var err error
	if _, ok := scope.Current(ctx); ok {
		err = s.cache.Delete(ctx, cache.Resource{Module: "settings", Kind: "value", ID: ch.Key, Private: true})
	}
	err = errors.Join(err, s.invalidateDistCache(ctx))
	s.notifyReload(ctx, ch)
	return err
}

// Reload evicts cached values for keys (or all defined keys when empty) and
// notifies registered reload listeners.
func (s *Service) Reload(ctx context.Context, keys ...string) error {
	if s == nil || ctx == nil {
		return ErrInvalid
	}
	if len(keys) == 0 {
		for k := range s.definitions {
			keys = append(keys, k)
		}
		slices.Sort(keys)
	}
	var joined error
	for _, k := range keys {
		if _, ok := s.definitions[k]; !ok {
			return ErrInvalid
		}
		joined = errors.Join(joined, s.HandleChange(ctx, Change{Key: k}))
	}
	return joined
}

// ChainEntry represents one standard layer in a setting's resolution chain.
type ChainEntry struct {
	Layer   LayerName       `json:"layer"`
	Defined bool            `json:"defined"`
	Value   json.RawMessage `json:"value,omitempty"`
	Active  bool            `json:"active"`
	Locked  bool            `json:"locked"`
}

// Inspection reports the full metadata, lock state, effective value, and
// ordered layer-by-layer resolution chain for a setting. Secret values are
// masked as "[REDACTED]" to prevent accidental leakage over management APIs.
type Inspection struct {
	Key               string          `json:"key"`
	Group             string          `json:"group,omitempty"`
	DisplayName       string          `json:"display_name,omitempty"`
	Description       string          `json:"description,omitempty"`
	Inherit           bool            `json:"inherit"`
	DisallowUserLayer bool            `json:"disallow_user_layer,omitempty"`
	Encrypted         bool            `json:"encrypted"`
	Locked            bool            `json:"locked"`
	Version           uint64          `json:"version"`
	EffectiveLayer    LayerName       `json:"effective_layer"`
	Effective         json.RawMessage `json:"effective"`
	Chain             []ChainEntry    `json:"chain"`
}

type encryptedEnvelope struct {
	Ciphertext string `json:"__pangolin_enc"`
}

func settingAAD(l Layer, key string) []byte {
	return []byte(fmt.Sprintf("%s|%s|%s|%s|%s|%s",
		l.Ref.TenantID, l.Ref.Kind, l.Ref.ID, l.User.Kind, l.User.ID, key,
	))
}

func validateDefinitionValue(d Definition, value json.RawMessage) error {
	if !json.Valid(value) {
		return ErrInvalid
	}
	if d.Validate != nil && d.Validate(value) != nil {
		return ErrInvalid
	}
	if d.ListItemValidator != nil || d.ListItemKey != nil {
		var items []json.RawMessage
		if err := json.Unmarshal(value, &items); err != nil {
			return ErrInvalid
		}
		seenKeys := map[string]bool{}
		for _, item := range items {
			if d.ListItemValidator != nil {
				if err := d.ListItemValidator(item); err != nil {
					return fmt.Errorf("%w: %w", ErrInvalid, err)
				}
			}
			if d.ListItemKey != nil {
				k, err := d.ListItemKey(item)
				if err != nil || strings.TrimSpace(k) == "" {
					return ErrInvalid
				}
				if seenKeys[k] {
					return fmt.Errorf("%w: duplicate list item key %q", ErrInvalid, k)
				}
				seenKeys[k] = true
			}
		}
	}
	return nil
}

func (s *Service) sealValue(ctx context.Context, d Definition, layer Layer, plaintext json.RawMessage) (json.RawMessage, error) {
	if !d.Encrypted {
		return append(json.RawMessage(nil), plaintext...), nil
	}
	if s.encryptor == nil {
		return nil, ErrEncryptorRequired
	}
	sealed, err := s.encryptor.Encrypt(ctx, s.encryptionPurpose, plaintext, settingAAD(layer, d.Key))
	if err != nil {
		return nil, err
	}
	wrapped, err := json.Marshal(encryptedEnvelope{Ciphertext: string(sealed)})
	if err != nil {
		return nil, err
	}
	return wrapped, nil
}

func (s *Service) openValue(ctx context.Context, d Definition, layer Layer, stored json.RawMessage) (json.RawMessage, error) {
	if !d.Encrypted {
		return append(json.RawMessage(nil), stored...), nil
	}
	if s.encryptor == nil {
		return nil, ErrEncryptorRequired
	}
	var env encryptedEnvelope
	if err := json.Unmarshal(stored, &env); err != nil || env.Ciphertext == "" {
		return nil, ErrInvalid
	}
	plain, err := s.encryptor.Decrypt(ctx, s.encryptionPurpose, []byte(env.Ciphertext), settingAAD(layer, d.Key))
	if err != nil {
		return nil, err
	}
	if !json.Valid(plain) {
		return nil, ErrInvalid
	}
	return json.RawMessage(plain), nil
}

type detailedCapable interface {
	supportsDetailed() bool
}

func isDetailedProvider(p Provider) bool {
	dp, ok := p.(DetailedProvider)
	if !ok {
		return false
	}
	if dc, ok := dp.(detailedCapable); ok {
		return dc.supportsDetailed()
	}
	return true
}

// IsLocked reports whether key is locked against runtime mutations by
// WithLockedKeys or a LockChecker provider (such as WithLockedConfiguration).
func (s *Service) IsLocked(key string) bool {
	if s == nil || key == "" {
		return false
	}
	return s.isLocked(key)
}

func (s *Service) isLocked(key string) bool {
	if s.lockedKeys[key] {
		return true
	}
	if lc, ok := s.provider.(LockChecker); ok {
		return lc.IsLocked(key)
	}
	return false
}

func (s *Service) resolveDetailed(
	ctx context.Context,
	dp DetailedProvider,
	d Definition,
	o standardOrder,
	r cache.Resource,
	raw []byte,
	hit bool,
	useScopedCache bool,
) (Result, error) {
	ds, err := dp.ReadDetailed(ctx, o.addrs, d.Key)
	if err != nil {
		return Result{}, err
	}
	locked := ds.Locked || s.isLocked(d.Key)
	if useScopedCache && !d.Encrypted && hit {
		var cached struct {
			Result   Result
			Layers   []Layer
			Revision string
			Locked   bool
		}
		if json.Unmarshal(raw, &cached) == nil &&
			cached.Result.Version == ds.Version &&
			cached.Revision == ds.Revision &&
			cached.Locked == locked &&
			slices.Equal(cached.Layers, o.addrs) {
			return cached.Result, nil
		}
	}

	result := Result{Version: ds.Version}
	if locked && ds.ConfigFound {
		if validateDefinitionValue(d, ds.ConfigValue) != nil {
			return Result{}, ErrInvalid
		}
		result.Candidates = append(result.Candidates, append(json.RawMessage(nil), ds.ConfigValue...))
	}
	for _, addr := range o.addrs {
		stored, ok := ds.ByLayer[addr]
		if !ok {
			continue
		}
		plain, err := s.openValue(ctx, d, addr, stored)
		if err != nil {
			return Result{}, err
		}
		if validateDefinitionValue(d, plain) != nil {
			return Result{}, ErrInvalid
		}
		result.Candidates = append(result.Candidates, plain)
	}
	if !locked && ds.ConfigFound {
		if validateDefinitionValue(d, ds.ConfigValue) != nil {
			return Result{}, ErrInvalid
		}
		result.Candidates = append(result.Candidates, append(json.RawMessage(nil), ds.ConfigValue...))
	}
	result.Candidates = append(result.Candidates, append(json.RawMessage(nil), d.Default...))
	result.Value = append(json.RawMessage(nil), result.Candidates[0]...)

	// Never cache decrypted secrets in the shared/in-memory cache.
	if useScopedCache && !d.Encrypted {
		encoded, _ := json.Marshal(struct {
			Result   Result
			Layers   []Layer
			Revision string
			Locked   bool
		}{result, o.addrs, ds.Revision, locked})
		_ = s.cache.Set(ctx, r, encoded, s.ttl)
	}
	return result, nil
}

// Inspect returns the full resolution chain and lock status for key.
// Encrypted values are redacted as "[REDACTED]".
func (s *Service) Inspect(ctx context.Context, key string) (Inspection, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return Inspection{}, scope.ErrDenied
	}
	d, ok := s.definitions[key]
	if !ok {
		return Inspection{}, ErrInvalid
	}
	o, err := s.order(ctx, b, d)
	if err != nil {
		return Inspection{}, err
	}
	var ds DetailedSnapshot
	if dp, ok := s.provider.(DetailedProvider); ok {
		ds, err = dp.ReadDetailed(ctx, o.addrs, key)
		if err != nil {
			return Inspection{}, err
		}
	} else {
		snap, err := s.provider.Read(ctx, o.addrs, key)
		if err != nil {
			return Inspection{}, err
		}
		byLayer := make(map[Layer]json.RawMessage, len(snap.Values))
		for i, v := range snap.Values {
			if i < len(o.addrs) {
				byLayer[o.addrs[i]] = append(json.RawMessage(nil), v...)
			}
		}
		ds = DetailedSnapshot{Version: snap.Version, ByLayer: byLayer}
	}
	locked := ds.Locked || s.isLocked(key)

	mask := func(val json.RawMessage) json.RawMessage {
		if d.Encrypted {
			return append(json.RawMessage(nil), RedactedValue...)
		}
		return append(json.RawMessage(nil), val...)
	}

	chain := make([]ChainEntry, 0, len(o.names)+1)
	hasConfigLayer := false
	addrIdx := 0
	for _, name := range o.names {
		entry := ChainEntry{Layer: name}
		switch name {
		case LayerConfig:
			hasConfigLayer = true
			if ds.ConfigFound {
				if validateDefinitionValue(d, ds.ConfigValue) != nil {
					return Inspection{}, ErrInvalid
				}
				entry.Defined = true
				entry.Value = mask(ds.ConfigValue)
			}
			entry.Locked = locked
		case LayerDefault:
			entry.Defined = true
			entry.Value = mask(d.Default)
		default:
			if addrIdx < len(o.addrs) {
				addr := o.addrs[addrIdx]
				addrIdx++
				if stored, exists := ds.ByLayer[addr]; exists {
					plain, err := s.openValue(ctx, d, addr, stored)
					if err != nil {
						return Inspection{}, err
					}
					if validateDefinitionValue(d, plain) != nil {
						return Inspection{}, ErrInvalid
					}
					entry.Defined = true
					entry.Value = mask(plain)
				}
			}
		}
		chain = append(chain, entry)
	}
	if locked && ds.ConfigFound && !hasConfigLayer {
		if validateDefinitionValue(d, ds.ConfigValue) != nil {
			return Inspection{}, ErrInvalid
		}
		chain = append([]ChainEntry{{
			Layer:   LayerConfig,
			Defined: true,
			Value:   mask(ds.ConfigValue),
			Locked:  true,
		}}, chain...)
	}

	// Determine the winning Active layer.
	activeIdx := -1
	if locked {
		for i := range chain {
			if chain[i].Layer == LayerConfig && chain[i].Defined {
				activeIdx = i
				break
			}
		}
	}
	if activeIdx < 0 {
		for i := range chain {
			if chain[i].Defined {
				activeIdx = i
				break
			}
		}
	}
	var effLayer LayerName
	var effVal json.RawMessage
	if activeIdx >= 0 {
		chain[activeIdx].Active = true
		effLayer = chain[activeIdx].Layer
		effVal = append(json.RawMessage(nil), chain[activeIdx].Value...)
	}

	return Inspection{
		Key:               d.Key,
		Group:             d.Group,
		DisplayName:       d.DisplayName,
		Description:       d.Description,
		Inherit:           d.Inherit,
		DisallowUserLayer: d.DisallowUserLayer,
		Encrypted:         d.Encrypted,
		Locked:            locked,
		Version:           ds.Version,
		EffectiveLayer:    effLayer,
		Effective:         effVal,
		Chain:             chain,
	}, nil
}

// ListInspections inspects every registered definition sorted by key.
func (s *Service) ListInspections(ctx context.Context) ([]Inspection, error) {
	keys := make([]string, 0, len(s.definitions))
	for k := range s.definitions {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]Inspection, 0, len(keys))
	for _, k := range keys {
		ins, err := s.Inspect(ctx, k)
		if err != nil {
			return nil, err
		}
		out = append(out, ins)
	}
	return out, nil
}

func (s *Service) targetLayerForName(b scope.ScopeBinding, layerName LayerName) (Layer, string, error) {
	switch layerName {
	case "", ownLayerName(b.Ref.Kind):
		return Layer{Ref: b.Ref}, PermissionWrite, nil
	case LayerUser:
		return Layer{Ref: b.Ref, User: b.Principal}, PermissionWriteUser, nil
	case LayerGlobal:
		return Layer{}, PermissionWriteGlobal, nil
	default:
		return Layer{}, "", ErrInvalid
	}
}

// UpdateLayer updates a setting at LayerUser, the active scope layer, or
// LayerGlobal, enforcing the corresponding permission and lock checks.
func (s *Service) UpdateLayer(ctx context.Context, a policy.Authorizer, layerName LayerName, key string, value json.RawMessage) (uint64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	layer, perm, err := s.targetLayerForName(b, layerName)
	if err != nil {
		return 0, err
	}
	if err := policy.Require(ctx, a, perm, nil); err != nil {
		return 0, err
	}
	return s.putLayerInternal(ctx, layer, key, value)
}

func (s *Service) putLayerInternal(ctx context.Context, layer Layer, key string, value json.RawMessage) (uint64, error) {
	d, ok := s.definitions[key]
	if !ok {
		return 0, ErrInvalid
	}
	if d.DisallowUserLayer && layer.User != (scope.PrincipalRef{}) {
		return 0, ErrInvalid
	}
	if s.isLocked(key) {
		return 0, ErrLocked
	}
	if err := validateDefinitionValue(d, value); err != nil {
		return 0, err
	}
	// Run list-item removal pre-delete protection hook when updating a list setting.
	if d.BeforeItemRemove != nil && d.ListItemKey != nil {
		if prev, exists, err := s.readLayerPlaintext(ctx, d, layer); err != nil {
			return 0, err
		} else if exists {
			if err := checkRemovedListItems(ctx, d, layer, prev, value); err != nil {
				return 0, err
			}
		}
	}
	toStore, err := s.sealValue(ctx, d, layer, value)
	if err != nil {
		return 0, err
	}
	w, ok := s.provider.(interface {
		Put(context.Context, Layer, string, json.RawMessage) (uint64, error)
	})
	if !ok {
		return 0, ErrInvalid
	}
	version, err := w.Put(ctx, layer, key, toStore)
	if version > 0 {
		err = errors.Join(err, s.cache.Delete(ctx, cache.Resource{Module: "settings", Kind: "value", ID: key, Private: true}), s.invalidateDistCache(ctx))
		s.notifyReload(ctx, Change{Layer: layer, Key: key, Version: version})
	}
	return version, err
}

func (s *Service) readLayerPlaintext(ctx context.Context, d Definition, layer Layer) (json.RawMessage, bool, error) {
	if !isDetailedProvider(s.provider) {
		return nil, false, ErrInvalid
	}
	dp := s.provider.(DetailedProvider)
	ds, err := dp.ReadDetailed(ctx, []Layer{layer}, d.Key)
	if err != nil {
		return nil, false, err
	}
	stored, exists := ds.ByLayer[layer]
	if !exists {
		return nil, false, nil
	}
	plain, err := s.openValue(ctx, d, layer, stored)
	if err != nil {
		return nil, false, err
	}
	return plain, true, nil
}

func checkRemovedListItems(ctx context.Context, d Definition, layer Layer, prevRaw, nextRaw json.RawMessage) error {
	var prevItems, nextItems []json.RawMessage
	if err := json.Unmarshal(prevRaw, &prevItems); err != nil {
		return nil
	}
	if err := json.Unmarshal(nextRaw, &nextItems); err != nil {
		return ErrInvalid
	}
	nextKeys := make(map[string]bool, len(nextItems))
	for _, item := range nextItems {
		k, err := d.ListItemKey(item)
		if err != nil {
			return ErrInvalid
		}
		nextKeys[k] = true
	}
	for _, item := range prevItems {
		k, err := d.ListItemKey(item)
		if err != nil {
			continue
		}
		if !nextKeys[k] {
			if err := d.BeforeItemRemove(ctx, layer, k, item); err != nil {
				return fmt.Errorf("%w: %w", ErrDeleteProtected, err)
			}
		}
	}
	return nil
}

// Delete removes/resets a setting at the active scope layer, invoking any
// BeforeDelete protection hook first.
func (s *Service) Delete(ctx context.Context, a policy.Authorizer, key string) (uint64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	return s.DeleteLayer(ctx, a, ownLayerName(b.Ref.Kind), key)
}

// DeleteLayer removes/resets a setting at LayerUser, own scope, or LayerGlobal.
func (s *Service) DeleteLayer(ctx context.Context, a policy.Authorizer, layerName LayerName, key string) (uint64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	layer, perm, err := s.targetLayerForName(b, layerName)
	if err != nil {
		return 0, err
	}
	if err := policy.Require(ctx, a, perm, nil); err != nil {
		return 0, err
	}
	d, ok := s.definitions[key]
	if !ok {
		return 0, ErrInvalid
	}
	if d.DisallowUserLayer && layer.User != (scope.PrincipalRef{}) {
		return 0, ErrInvalid
	}
	if s.isLocked(key) {
		return 0, ErrLocked
	}
	if d.BeforeDelete != nil {
		if current, exists, err := s.readLayerPlaintext(ctx, d, layer); err != nil {
			return 0, err
		} else if exists {
			if err := d.BeforeDelete(ctx, layer, current); err != nil {
				return 0, fmt.Errorf("%w: %w", ErrDeleteProtected, err)
			}
		}
	}
	del, ok := s.provider.(DeleteProvider)
	if !ok {
		return 0, ErrInvalid
	}
	version, err := del.Delete(ctx, layer, key)
	if version > 0 {
		err = errors.Join(err, s.cache.Delete(ctx, cache.Resource{Module: "settings", Kind: "value", ID: key, Private: true}), s.invalidateDistCache(ctx))
		s.notifyReload(ctx, Change{Layer: layer, Key: key, Version: version})
	}
	return version, err
}

// ReadDetailed implements DetailedProvider on MemoryProvider.
func (p *MemoryProvider) ReadDetailed(ctx context.Context, layers []Layer, key string) (DetailedSnapshot, error) {
	if ctx == nil {
		return DetailedSnapshot{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return DetailedSnapshot{}, err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	ds := DetailedSnapshot{
		Version: p.version,
		ByLayer: make(map[Layer]json.RawMessage, len(layers)),
	}
	for _, l := range layers {
		if v, ok := p.values[l][key]; ok {
			ds.ByLayer[l] = append(json.RawMessage(nil), v...)
		}
	}
	return ds, nil
}

// Delete removes a stored key at l and increments the version monotonically.
func (p *MemoryProvider) Delete(ctx context.Context, l Layer, key string) (uint64, error) {
	if ctx == nil || key == "" || l.Ref != (scope.ScopeRef{}) && scope.Validate(l.Ref) != nil {
		return 0, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	p.mu.Lock()
	if bucket := p.values[l]; bucket != nil {
		delete(bucket, key)
	}
	p.version++
	version := p.version
	p.mu.Unlock()
	if p.publisher != nil {
		if err := p.publisher.Publish(ctx, Change{Layer: l, Key: key, Version: version}); err != nil {
			return version, fmt.Errorf("setting deleted at version %d; invalidation failed: %w", version, err)
		}
	}
	return version, nil
}

// RunAtomic executes fn under MemoryProvider's write lock with copy-on-write
// rollback semantics: if fn returns a non-nil error, all mutations performed
// through tx are reverted cleanly and no Change notifications are published.
func (p *MemoryProvider) RunAtomic(ctx context.Context, fn func(tx WritableProvider) error) error {
	if p == nil || ctx == nil || fn == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			p.mu.Unlock()
		}
	}()
	staged := make(map[Layer]map[string]json.RawMessage, len(p.values))
	for l, m := range p.values {
		cp := make(map[string]json.RawMessage, len(m))
		for k, v := range m {
			cp[k] = append(json.RawMessage(nil), v...)
		}
		staged[l] = cp
	}
	tx := &memTx{values: staged, version: p.version}
	defer tx.close()
	if err := fn(tx); err != nil {
		return err
	}
	committedValues, committedVersion, changes := tx.commitAndClose()
	p.values = committedValues
	p.version = committedVersion
	pub := p.publisher
	unlocked = true
	p.mu.Unlock()
	if pub != nil {
		var pubErrs []error
		for _, ch := range changes {
			if err := pub.Publish(ctx, ch); err != nil {
				pubErrs = append(pubErrs, fmt.Errorf("setting stored at version %d; invalidation failed: %w", ch.Version, err))
			}
		}
		if len(pubErrs) > 0 {
			return errors.Join(pubErrs...)
		}
	}
	return nil
}

type memTx struct {
	mu      sync.Mutex
	closed  bool
	values  map[Layer]map[string]json.RawMessage
	version uint64
	changes []Change
}

func (t *memTx) close() {
	t.mu.Lock()
	t.closed = true
	t.values = nil
	t.changes = nil
	t.mu.Unlock()
}

func (t *memTx) commitAndClose() (map[Layer]map[string]json.RawMessage, uint64, []Change) {
	t.mu.Lock()
	defer t.mu.Unlock()
	vals := t.values
	ver := t.version
	ch := t.changes
	t.closed = true
	t.values = nil
	t.changes = nil
	return vals, ver, ch
}

func (t *memTx) Read(ctx context.Context, layers []Layer, key string) (Snapshot, error) {
	if ctx == nil {
		return Snapshot{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return Snapshot{}, ErrTxClosed
	}
	snap := Snapshot{Version: t.version}
	for _, l := range layers {
		if v, ok := t.values[l][key]; ok {
			snap.Values = append(snap.Values, append(json.RawMessage(nil), v...))
		}
	}
	return snap, nil
}

func (t *memTx) ReadDetailed(ctx context.Context, layers []Layer, key string) (DetailedSnapshot, error) {
	if ctx == nil {
		return DetailedSnapshot{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return DetailedSnapshot{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return DetailedSnapshot{}, ErrTxClosed
	}
	ds := DetailedSnapshot{Version: t.version, ByLayer: make(map[Layer]json.RawMessage, len(layers))}
	for _, l := range layers {
		if v, ok := t.values[l][key]; ok {
			ds.ByLayer[l] = append(json.RawMessage(nil), v...)
		}
	}
	return ds, nil
}

func (t *memTx) Put(ctx context.Context, l Layer, key string, value json.RawMessage) (uint64, error) {
	if ctx == nil || key == "" || !json.Valid(value) || l.Ref != (scope.ScopeRef{}) && scope.Validate(l.Ref) != nil {
		return 0, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, ErrTxClosed
	}
	if t.values[l] == nil {
		t.values[l] = map[string]json.RawMessage{}
	}
	t.values[l][key] = append(json.RawMessage(nil), value...)
	t.version++
	t.changes = append(t.changes, Change{Layer: l, Key: key, Version: t.version})
	return t.version, nil
}

func (t *memTx) Delete(ctx context.Context, l Layer, key string) (uint64, error) {
	if ctx == nil || key == "" || l.Ref != (scope.ScopeRef{}) && scope.Validate(l.Ref) != nil {
		return 0, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, ErrTxClosed
	}
	if bucket := t.values[l]; bucket != nil {
		delete(bucket, key)
	}
	t.version++
	t.changes = append(t.changes, Change{Layer: l, Key: key, Version: t.version})
	return t.version, nil
}

var (
	_ DetailedProvider = (*MemoryProvider)(nil)
	_ DeleteProvider   = (*MemoryProvider)(nil)
	_ AtomicProvider   = (*MemoryProvider)(nil)
	_ DetailedProvider = (*ConfigurationProvider)(nil)
	_ DeleteProvider   = (*ConfigurationProvider)(nil)
	_ LockChecker      = (*ConfigurationProvider)(nil)
)
