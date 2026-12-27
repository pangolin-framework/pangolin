// Package settings resolves versioned settings through trusted scope ancestry.
// Standard layers are explicitly ordered Default < Config < Global < Tenant <
// Enterprise < Organization < User; Enterprise and Organization participate
// only for their trusted scope kinds.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	ErrInvalid           = errors.New("SETTING_INVALID")
	ErrNotDefined        = errors.New("SETTING_NOT_DEFINED")
	ErrLocked            = errors.New("SETTING_LOCKED")
	ErrDeleteProtected   = errors.New("SETTING_DELETE_PROTECTED")
	ErrEncryptorRequired = errors.New("SETTING_ENCRYPTOR_REQUIRED")
	ErrTxClosed          = errors.New("SETTING_TX_CLOSED")
)

// LayerName explicitly distinguishes the standard settings layers. The
// resolution precedence from highest to lowest is User > Organization >
// Enterprise > Tenant > Global > Config > Default. Enterprise and Organization
// participate only for their trusted scope kinds, so a tenant-only composition
// resolves exactly the five standard layers and never invents organization
// layers.
type LayerName string

const (
	LayerUser         LayerName = "user"
	LayerOrganization LayerName = "organization"
	LayerEnterprise   LayerName = "enterprise"
	LayerTenant       LayerName = "tenant"
	LayerGlobal       LayerName = "global"
	LayerConfig       LayerName = "config"
	LayerDefault      LayerName = "default"
)

// Layer is a provider address. User is always local to Ref, including tenant
// scope. The empty Layer (zero Ref and zero User) addresses the Global layer,
// the mutable composition-owned application-wide store; configuration is a
// separate standard layer below Global and never stores through this address.
type Layer struct {
	Ref  scope.ScopeRef
	User scope.PrincipalRef
}

// Definition declares a typed runtime setting, its fallback default, layer
// participation rules, and intrinsic domain validation.
//
// Design rule for developers and AI agents — separate DOMAIN VALIDITY BOUNDS
// from ADJUSTABLE MANAGEMENT POLICIES:
//   - Put intrinsic domain, protocol, or mathematical invariants in Validate
//     (e.g., percentage 0..100, TCP port 0..65535, duration > 0, valid URL).
//   - Keep adjustable operational or administrative policies (e.g., max upload
//     size 50 MiB, scan timeout 120s) in Default with DisallowUserLayer: true,
//     and do NOT hardcode those policy values as upper bounds in Validate —
//     operators and tenants must remain able to raise or lower them at runtime.
type Definition struct {
	// Key is the unique setting identifier (dots are literal characters, not split
	// paths; Config lookups match the exact key "Settings:" + Key).
	Key string

	// Default is the lowest-precedence JSON fallback (Default < Config < Global <
	// Tenant < Enterprise < Organization < User).
	//
	// WARNING for features.Definition{Ceiling: true}: Default IS included in the
	// ceiling intersection (Candidates ends with Default). When a setting backs a
	// Ceiling feature, Default MUST be the true domain/system maximum (e.g., true
	// for a boolean switch or 100 for a percentage cap), NOT an everyday policy
	// default like 50 MiB or 120s, which would become an unbreakable cap.
	Default json.RawMessage

	// Inherit controls whether Resolve walks Enterprise, Tenant, Global, and
	// Config above Default. When false, only User (unless DisallowUserLayer),
	// own-scope, and Default participate (unless locked by WithLockedConfiguration).
	Inherit bool

	// DisallowUserLayer MUST be true for tenant/organization administrative or
	// security policies (e.g., upload limit 50 MiB, scan timeout 120s, API key
	// rules, AI governance switches) so ordinary users holding settings.write.user
	// cannot override or weaken scope policy on LayerUser. Leave false only for
	// true personal preferences (e.g., theme, locale).
	DisallowUserLayer bool

	// Validate enforces ONLY intrinsic domain/protocol/mathematical invariants
	// determined by domain know-how — for example:
	//   - percentage: 0 <= v <= 100
	//   - TCP port:   0 <= v <= 65535
	//   - upload cap or timeout: v > 0 (positive bytes or seconds)
	// NEVER hardcode an adjustable administrative policy (such as <= 50 MiB or
	// <= 120s) inside Validate, or admins will be unable to raise it via Settings
	// without changing code and redeploying.
	Validate func(json.RawMessage) error

	// Group is an optional metadata group label returned by Inspect.
	Group string
	// DisplayName is an optional human-readable label returned by Inspect.
	DisplayName string
	// Description is an optional human-readable explanation returned by Inspect.
	Description string

	// Encrypted seals stored values at rest using AES-256-GCM bound to (layer, key)
	// AAD, requires WithEncryptor, masks Inspect output as "[REDACTED]", and skips
	// caching. Use only for secrets (SMTP passwords, API tokens), not ordinary policies.
	Encrypted bool

	// ListItemValidator enforces intrinsic domain invariants on each element when
	// the setting value is a JSON array.
	ListItemValidator func(json.RawMessage) error
	// ListItemKey extracts a unique stable identifier from each element of a JSON
	// array setting so duplicate items are rejected and deletions can be guarded.
	ListItemKey func(json.RawMessage) (string, error)
	// BeforeItemRemove guards removal of a keyed array element; returning an error
	// aborts the update with ErrDeleteProtected.
	BeforeItemRemove func(ctx context.Context, layer Layer, itemKey string, item json.RawMessage) error
	// BeforeDelete guards deleting/resetting a stored layer value; returning an
	// error aborts the delete with ErrDeleteProtected.
	BeforeDelete func(ctx context.Context, layer Layer, current json.RawMessage) error
}
type Snapshot struct {
	Version  uint64
	Values   []json.RawMessage
	Revision string
}
type Provider interface {
	Read(context.Context, []Layer, string) (Snapshot, error)
}

// Ancestry is trusted infrastructure. It returns the current parent, never a DTO hint.
type Ancestry interface {
	Parent(context.Context, scope.ScopeBinding) (scope.ScopeRef, bool, error)
}
type Cache interface {
	Get(context.Context, cache.Resource) ([]byte, bool, error)
	Set(context.Context, cache.Resource, []byte, time.Duration) error
	Delete(context.Context, cache.Resource) error
}

// Result carries the winning value and every standard candidate in precedence
// order, highest priority first, ending with the declared default.
type Result struct {
	Value      json.RawMessage
	Version    uint64
	Candidates []json.RawMessage
}
type Service struct {
	provider          Provider
	cache             Cache
	ancestry          Ancestry
	scopeAncestry     scope.Ancestry
	ttl               time.Duration
	distCache         kcache.Store
	distTTL           time.Duration
	distEpochTTL      time.Duration
	definitions       map[string]Definition
	encryptor         keyring.EnvelopeEncryptor
	encryptionPurpose string
	lockedKeys        map[string]bool
	reloadMu          sync.RWMutex
	reloadListeners   []func(context.Context, Change)
}

// WithScopeAncestry attaches a multi-hop/parallel scope.Ancestry resolver so
// Resolve and Layers dynamically walk arbitrary custom and parallel hierarchies
// in Kahn topological priority order (without altering existing single-parent
// settings.Ancestry behavior when unset).
func (s *Service) WithScopeAncestry(a scope.Ancestry) *Service {
	if s != nil {
		s.scopeAncestry = a
	}
	return s
}

func New(provider Provider, c Cache, ancestry Ancestry, ttl time.Duration, definitions ...Definition) (*Service, error) {
	if provider == nil || c == nil || ttl <= 0 {
		return nil, ErrInvalid
	}
	s := &Service{
		provider:          provider,
		cache:             c,
		ancestry:          ancestry,
		ttl:               ttl,
		definitions:       map[string]Definition{},
		encryptionPurpose: keyring.PurposeSettingsEncryption,
		lockedKeys:        map[string]bool{},
	}
	for _, d := range definitions {
		if d.Key == "" || validateDefinitionValue(d, d.Default) != nil {
			return nil, ErrInvalid
		}
		if _, ok := s.definitions[d.Key]; ok {
			return nil, ErrInvalid
		}
		d.Default = append(json.RawMessage(nil), d.Default...)
		s.definitions[d.Key] = d
	}
	return s, nil
}
func ownLayerName(kind string) LayerName {
	switch kind {
	case "tenant":
		return LayerTenant
	case "org.enterprise":
		return LayerEnterprise
	case "org.organization":
		return LayerOrganization
	default:
		return LayerName(kind)
	}
}

// standardOrder is the exact layer sequence for one resolution: names list
// every standard layer, addrs lists the provider addresses that can store a
// value. Config and Default carry no address: configuration enters through a
// Provider (WithConfiguration) and the default lives in Definition.
type standardOrder struct {
	names []LayerName
	addrs []Layer
}

func (s *Service) order(ctx context.Context, b scope.ScopeBinding, d Definition) (standardOrder, error) {
	var o standardOrder
	if !d.DisallowUserLayer {
		o.names = append(o.names, LayerUser)
		o.addrs = append(o.addrs, Layer{Ref: b.Ref, User: b.Principal})
	}
	o.names = append(o.names, ownLayerName(b.Ref.Kind))
	o.addrs = append(o.addrs, Layer{Ref: b.Ref})
	if !d.Inherit {
		o.names = append(o.names, LayerDefault)
		return o, nil
	}
	sa := s.scopeAncestry
	if sa == nil && s.ancestry != nil {
		if cast, ok := s.ancestry.(scope.Ancestry); ok {
			sa = cast
		}
	}
	if sa != nil {
		ancestors, err := sa.Ancestors(ctx, b)
		if err != nil {
			return standardOrder{}, err
		}
		seen := map[scope.ScopeRef]bool{b.Ref: true}
		for _, anc := range ancestors {
			if scope.Validate(anc.Ref) != nil || anc.Ref.TenantID != b.Ref.TenantID {
				return standardOrder{}, scope.ErrDenied
			}
			if seen[anc.Ref] {
				continue
			}
			seen[anc.Ref] = true
			o.names = append(o.names, ownLayerName(anc.Ref.Kind))
			o.addrs = append(o.addrs, Layer{Ref: anc.Ref})
		}
		tenantRef := scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID}
		if !seen[tenantRef] {
			o.names = append(o.names, LayerTenant)
			o.addrs = append(o.addrs, Layer{Ref: tenantRef})
		}
		o.names = append(o.names, LayerGlobal, LayerConfig, LayerDefault)
		o.addrs = append(o.addrs, Layer{})
		return o, nil
	}
	switch b.Ref.Kind {
	case "org.organization":
		if s.ancestry == nil {
			return standardOrder{}, scope.ErrAuthorityUnavailable
		}
		parent, ok, err := s.ancestry.Parent(ctx, b)
		if err != nil {
			return standardOrder{}, err
		}
		if ok {
			if scope.Validate(parent) != nil || parent.TenantID != b.Ref.TenantID || parent.Kind != "org.enterprise" {
				return standardOrder{}, scope.ErrDenied
			}
			o.names = append(o.names, LayerEnterprise)
			o.addrs = append(o.addrs, Layer{Ref: parent})
		}
	case "org.enterprise", "tenant":
	default:
		return standardOrder{}, scope.ErrKindUnsupported
	}
	if b.Ref.Kind != "tenant" {
		o.names = append(o.names, LayerTenant)
		o.addrs = append(o.addrs, Layer{Ref: scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID}})
	}
	o.names = append(o.names, LayerGlobal, LayerConfig, LayerDefault)
	o.addrs = append(o.addrs, Layer{})
	return o, nil
}

// Layers returns the exact standard layers Resolve consults for key, ordered
// from highest to lowest priority. Tenant-only bindings resolve the five
// standard layers; enterprise and standalone-organization bindings resolve
// six; organizations under an enterprise resolve seven. Definitions without
// Inherit consult only the user and own-scope layers before Default. Config
// yields values only when a configuration source is wired through
// WithConfiguration.
func (s *Service) Layers(ctx context.Context, key string) ([]LayerName, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d, ok := s.definitions[key]
	if !ok {
		return nil, ErrInvalid
	}
	o, err := s.order(ctx, b, d)
	if err != nil {
		return nil, err
	}
	return o.names, nil
}

// Resolve returns the highest-priority standard value for key, walking the
// explicit standard layers: the owner-local user layer (unless
// DisallowUserLayer is set), the own-scope layer, then for inheriting
// definitions the enterprise parent, tenant, Global and Config, and finally
// the declared default.
func (s *Service) Resolve(ctx context.Context, key string) (Result, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return Result{}, scope.ErrDenied
	}
	d, ok := s.definitions[key]
	if !ok {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalid, ErrNotDefined)
	}
	o, err := s.order(ctx, b, d)
	if err != nil {
		return Result{}, err
	}
	layers := o.addrs
	useDist := s.distCacheActive() && !d.Encrypted && !uow.InWriteTransaction(ctx)
	var distKey kcache.Key
	if useDist {
		if ck, ok := s.resolveDistCacheKey(ctx, b, layers, key); ok {
			distKey = ck
			if res, hit := s.readDistCached(ctx, ck); hit {
				return res, nil
			}
		}
	}
	r := cache.Resource{Module: "settings", Kind: "value", ID: key, Private: true}
	raw, hit, cacheErr := s.cache.Get(ctx, r)
	if dp, ok := s.provider.(DetailedProvider); ok && isDetailedProvider(dp) {
		res, err := s.resolveDetailed(ctx, dp, d, o, r, raw, hit && cacheErr == nil, true)
		if err == nil && useDist && distKey.Namespace != "" {
			s.writeDistCached(ctx, distKey, res)
		}
		return res, err
	}
	if d.Encrypted {
		return Result{}, ErrEncryptorRequired
	}
	// Provider snapshots are authoritative even if deletion/notification fails.
	// Never serve an unverified old cache value during an authority outage.
	snapshot, err := s.provider.Read(ctx, layers, key)
	if err != nil {
		return Result{}, err
	}
	locked := s.isLocked(d.Key)
	if hit && cacheErr == nil {
		var cached struct {
			Result   Result
			Layers   []Layer
			Revision string
			Locked   bool
		}
		if json.Unmarshal(raw, &cached) == nil &&
			cached.Result.Version == snapshot.Version &&
			cached.Revision == snapshot.Revision &&
			cached.Locked == locked &&
			slices.Equal(cached.Layers, layers) {
			return cached.Result, nil
		}
	}
	result := Result{Version: snapshot.Version}
	for _, value := range snapshot.Values {
		if validateDefinitionValue(d, value) != nil {
			return Result{}, ErrInvalid
		}
		result.Candidates = append(result.Candidates, append(json.RawMessage(nil), value...))
	}
	result.Candidates = append(result.Candidates, append(json.RawMessage(nil), d.Default...))
	result.Value = append(json.RawMessage(nil), result.Candidates[0]...)
	encoded, _ := json.Marshal(struct {
		Result   Result
		Layers   []Layer
		Revision string
		Locked   bool
	}{result, layers, snapshot.Revision, locked})
	// Cache is optional acceleration; authoritative reads remain usable.
	_ = s.cache.Set(ctx, r, encoded, s.ttl)
	if useDist && distKey.Namespace != "" {
		s.writeDistCached(ctx, distKey, result)
	}
	return result, nil
}

// ResolveTenant resolves a tenant-level policy setting for authentication and
// verification flows where scope.Current(ctx) has not been bound yet. It
// strictly requires a registered definition with DisallowUserLayer: true so
// personal LayerUser overrides can never participate.
//
// When WithDistributedCache is enabled and the definition is not Encrypted,
// ResolveTenant caches under a fixed system principal marker so hot-path
// auth checks perform zero database queries while staying invalidated in O(1)
// via the global settings epoch stamp. Ambient scoped s.cache is intentionally
// skipped so absent or unrelated request scopes never fail or leak.
func (s *Service) ResolveTenant(ctx context.Context, tenantID, key string) (Result, error) {
	if s == nil || ctx == nil {
		return Result{}, ErrInvalid
	}
	tenantRef := scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID}
	if scope.Validate(tenantRef) != nil {
		return Result{}, ErrInvalid
	}
	d, ok := s.definitions[key]
	if !ok {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalid, ErrNotDefined)
	}
	if !d.DisallowUserLayer {
		return Result{}, ErrInvalid
	}
	o := standardOrder{
		names: []LayerName{LayerTenant},
		addrs: []Layer{{Ref: tenantRef}},
	}
	if d.Inherit {
		o.names = append(o.names, LayerGlobal, LayerConfig, LayerDefault)
		o.addrs = append(o.addrs, Layer{})
	} else {
		o.names = append(o.names, LayerDefault)
	}
	useDist := s.distCacheActive() && !d.Encrypted && !uow.InWriteTransaction(ctx)
	var distKey kcache.Key
	if useDist {
		synthetic := scope.ScopeBinding{
			Ref:       tenantRef,
			Principal: scope.PrincipalRef{Kind: "system", ID: "__tenant__"},
		}
		if ck, ok := s.resolveDistCacheKey(ctx, synthetic, o.addrs, key); ok {
			distKey = ck
			if res, hit := s.readDistCached(ctx, ck); hit {
				return res, nil
			}
		}
	}
	if dp, ok := s.provider.(DetailedProvider); ok && isDetailedProvider(dp) {
		res, err := s.resolveDetailed(ctx, dp, d, o, cache.Resource{}, nil, false, false)
		if err == nil && useDist && distKey.Namespace != "" {
			s.writeDistCached(ctx, distKey, res)
		}
		return res, err
	}
	if d.Encrypted {
		return Result{}, ErrEncryptorRequired
	}
	snapshot, err := s.provider.Read(ctx, o.addrs, key)
	if err != nil {
		return Result{}, err
	}
	result := Result{Version: snapshot.Version}
	for _, value := range snapshot.Values {
		if validateDefinitionValue(d, value) != nil {
			return Result{}, ErrInvalid
		}
		result.Candidates = append(result.Candidates, append(json.RawMessage(nil), value...))
	}
	result.Candidates = append(result.Candidates, append(json.RawMessage(nil), d.Default...))
	result.Value = append(json.RawMessage(nil), result.Candidates[0]...)
	if useDist && distKey.Namespace != "" {
		s.writeDistCached(ctx, distKey, result)
	}
	return result, nil
}

type Change struct {
	Layer   Layer
	Key     string
	Version uint64
}
type Publisher interface {
	Publish(context.Context, Change) error
}
type PublisherFunc func(context.Context, Change) error

func (f PublisherFunc) Publish(c context.Context, v Change) error { return f(c, v) }

// MemoryProvider is a composition-owned source. Put is an administrative Port,
// never exposed directly to request bodies. Version increments are atomic.
// The empty Layer stores the Global layer shared by every tenant; every other
// address stores its exact owner.
type MemoryProvider struct {
	mu        sync.RWMutex
	values    map[Layer]map[string]json.RawMessage
	version   uint64
	publisher Publisher
}

func NewMemoryProvider(p Publisher) *MemoryProvider {
	return &MemoryProvider{values: map[Layer]map[string]json.RawMessage{}, publisher: p}
}
func (p *MemoryProvider) Read(ctx context.Context, layers []Layer, key string) (Snapshot, error) {
	if ctx == nil {
		return Snapshot{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	s := Snapshot{Version: p.version}
	for _, l := range layers {
		if v, ok := p.values[l][key]; ok {
			s.Values = append(s.Values, append(json.RawMessage(nil), v...))
		}
	}
	return s, nil
}

// Put persists the value before publishing. A notification error returns the new
// version and preserves its cause, so callers do not mistake it for a rollback.
func (p *MemoryProvider) Put(ctx context.Context, l Layer, key string, value json.RawMessage) (uint64, error) {
	if ctx == nil || key == "" || !json.Valid(value) || l.Ref != (scope.ScopeRef{}) && scope.Validate(l.Ref) != nil || l.User != (scope.PrincipalRef{}) && (l.User.ID == "" || l.Ref == (scope.ScopeRef{}) || l.User.Kind != "user" && l.User.Kind != "service") {
		return 0, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	p.mu.Lock()
	if p.values[l] == nil {
		p.values[l] = map[string]json.RawMessage{}
	}
	p.values[l][key] = append(json.RawMessage(nil), value...)
	p.version++
	version := p.version
	p.mu.Unlock()
	if p.publisher != nil {
		if err := p.publisher.Publish(ctx, Change{l, key, version}); err != nil {
			return version, fmt.Errorf("setting stored at version %d; invalidation failed: %w", version, err)
		}
	}
	return version, nil
}

// Update changes only the current exact scope. Broader/user-layer management
// uses a separately authorized application Port, never a caller-supplied owner.
func (s *Service) Update(ctx context.Context, a policy.Authorizer, key string, value json.RawMessage) (uint64, error) {
	if err := policy.Require(ctx, a, PermissionWrite, nil); err != nil {
		return 0, err
	}
	b, _ := scope.Current(ctx)
	return s.putLayerInternal(ctx, Layer{Ref: b.Ref}, key, value)
}
