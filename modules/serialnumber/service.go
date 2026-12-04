package serialnumber

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	keyRevision = "SerialNumber:Revision"
	keyIndex    = "SerialNumber:Index"
)

func dispenserLeafKey(name, field string) string {
	return "SerialNumber:Dispensers:" + name + ":" + field
}

var dispenserLeafFields = []string{
	"DisplayName",
	"Segments",
	"Period",
	"Start",
	"OverflowPolicy",
	"OverflowTiers",
	"WarningThresholds",
	"TierEpoch",
}

// SettingsStore is the subset of platform/settings storage required by
// SerialNumber. Both settings.MemoryProvider and settings/database.Store
// satisfy this interface directly with zero additional database tables.
type SettingsStore interface {
	ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error)
	Put(ctx context.Context, layer settings.Layer, key string, value json.RawMessage) (uint64, error)
	Delete(ctx context.Context, layer settings.Layer, key string) (uint64, error)
}

type cachedLayer struct {
	revision   string
	dispensers map[string]*CompiledTemplate
}

// Service manages tenant/host serial number definitions (persisted as flattened
// platform/settings keys with whole-tree layer replacement) and issues atomic
// serial numbers within UOW transactions.
type Service struct {
	settings SettingsStore
	counter  sequence.Counter
	sources  *ValueSourceRegistry
	localBus local.LocalEventBus
	i18nMgr  *i18n.Manager
	now      func() time.Time

	cacheMu sync.RWMutex
	cache   map[settings.Layer]*cachedLayer
}

// Option customizes Service.
type Option func(*Service)

// WithLocalBus wires an events/local.LocalEventBus to receive CapacityWarningEvent.
func WithLocalBus(bus local.LocalEventBus) Option {
	return func(s *Service) { s.localBus = bus }
}

// WithI18nManager wires platform/i18n.Manager for tenant timezone resolution.
func WithI18nManager(mgr *i18n.Manager) Option {
	return func(s *Service) { s.i18nMgr = mgr }
}

// WithClock overrides the UTC clock used for date segments and period keys.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// NewService constructs a SerialNumber Service backed by settingsStore, counter,
// and sources.
func NewService(settingsStore SettingsStore, counter sequence.Counter, sources *ValueSourceRegistry, opts ...Option) (*Service, error) {
	if settingsStore == nil || counter == nil {
		return nil, ErrInvalid
	}
	if sources == nil {
		sources = NewValueSourceRegistry()
	}
	s := &Service{
		settings: settingsStore,
		counter:  counter,
		sources:  sources,
		now:      time.Now,
		cache:    make(map[settings.Layer]*cachedLayer),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Catalog returns the ValueSourceRegistry catalog and supported rule options.
func (s *Service) Catalog() Catalog {
	return s.sources.Catalog()
}

// ListSourceValues queries paginated values from a registered CodeSet or
// ListableContextValueSource.
func (s *Service) ListSourceValues(ctx context.Context, sourceName, query string, page, pageSize int) (ValuePage, error) {
	return s.sources.ListValues(ctx, sourceName, query, page, pageSize)
}

// Validate validates def and returns capacities, start samples, and tier
// boundary transition preview samples.
func (s *Service) Validate(def Definition) ValidationReport {
	_, rep := Compile(def, s.sources)
	return rep
}

func globalLayer() settings.Layer { return settings.Layer{} }

func tenantLayerFromCtx(ctx context.Context) (settings.Layer, string, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return settings.Layer{}, "", scope.ErrDenied
	}
	if b.Ref.Kind == "host" || b.Ref.TenantID == "" {
		return globalLayer(), "", nil
	}
	return settings.Layer{
		Ref: scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID},
	}, b.Ref.TenantID, nil
}

func (s *Service) readLayerRevision(ctx context.Context, layer settings.Layer) (string, error) {
	snap, err := s.settings.ReadDetailed(ctx, []settings.Layer{layer}, keyRevision)
	if err != nil {
		return "", err
	}
	raw, ok := snap.ByLayer[layer]
	if !ok {
		return "", nil
	}
	var rev string
	if err := json.Unmarshal(raw, &rev); err != nil {
		return string(raw), nil
	}
	return rev, nil
}

func (s *Service) readLayerIndex(ctx context.Context, layer settings.Layer) ([]string, error) {
	snap, err := s.settings.ReadDetailed(ctx, []settings.Layer{layer}, keyIndex)
	if err != nil {
		return nil, err
	}
	raw, ok := snap.ByLayer[layer]
	if !ok {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, err
	}
	return names, nil
}

func (s *Service) readLayerDispenser(ctx context.Context, layer settings.Layer, name string) (Definition, bool, error) {
	segSnap, err := s.settings.ReadDetailed(ctx, []settings.Layer{layer}, dispenserLeafKey(name, "Segments"))
	if err != nil {
		return Definition{}, false, err
	}
	segRaw, ok := segSnap.ByLayer[layer]
	if !ok {
		return Definition{}, false, nil
	}
	def := Definition{Name: name}
	if err := json.Unmarshal(segRaw, &def.Segments); err != nil {
		return Definition{}, false, err
	}

	readField := func(field string, dest any) error {
		snap, err := s.settings.ReadDetailed(ctx, []settings.Layer{layer}, dispenserLeafKey(name, field))
		if err != nil {
			return err
		}
		if raw, exists := snap.ByLayer[layer]; exists && len(raw) > 0 && string(raw) != "null" {
			return json.Unmarshal(raw, dest)
		}
		return nil
	}
	if err := readField("DisplayName", &def.DisplayName); err != nil {
		return Definition{}, false, err
	}
	if err := readField("Period", &def.Period); err != nil {
		return Definition{}, false, err
	}
	if err := readField("Start", &def.Start); err != nil {
		return Definition{}, false, err
	}
	if err := readField("OverflowPolicy", &def.OverflowPolicy); err != nil {
		return Definition{}, false, err
	}
	if err := readField("OverflowTiers", &def.OverflowTiers); err != nil {
		return Definition{}, false, err
	}
	if err := readField("WarningThresholds", &def.WarningThresholds); err != nil {
		return Definition{}, false, err
	}
	if err := readField("TierEpoch", &def.TierEpoch); err != nil {
		return Definition{}, false, err
	}
	return def, true, nil
}

func (s *Service) loadLayer(ctx context.Context, layer settings.Layer) (map[string]*CompiledTemplate, error) {
	rev, err := s.readLayerRevision(ctx, layer)
	if err != nil {
		return nil, err
	}
	s.cacheMu.RLock()
	if cl, ok := s.cache[layer]; ok && cl.revision == rev {
		res := cl.dispensers
		s.cacheMu.RUnlock()
		return res, nil
	}
	s.cacheMu.RUnlock()

	names, err := s.readLayerIndex(ctx, layer)
	if err != nil {
		return nil, err
	}
	loaded := make(map[string]*CompiledTemplate, len(names))
	for _, name := range names {
		def, found, err := s.readLayerDispenser(ctx, layer, name)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		ct, rep := Compile(def, s.sources)
		if !rep.Valid {
			continue
		}
		loaded[name] = ct
	}
	s.cacheMu.Lock()
	s.cache[layer] = &cachedLayer{revision: rev, dispensers: loaded}
	s.cacheMu.Unlock()
	return loaded, nil
}

// SaveDispenser validates and persists def as flattened keys in either the
// Host (Global) layer or the active Tenant layer. Pure tail-appends of disjoint
// OverflowTiers preserve TierEpoch & StructureHash for zero-downtime expansion;
// modifying existing OverflowTiers bumps TierEpoch to isolate the new sequence.
func (s *Service) SaveDispenser(ctx context.Context, def Definition, hostLayer bool) (DispenserView, error) {
	if s == nil || ctx == nil {
		return DispenserView{}, ErrInvalid
	}
	var layer settings.Layer
	if hostLayer {
		layer = globalLayer()
	} else {
		var err error
		layer, _, err = tenantLayerFromCtx(ctx)
		if err != nil {
			return DispenserView{}, err
		}
	}

	def.Name = strings.TrimSpace(def.Name)
	// Preserve or bump TierEpoch based on existing definition in the target layer.
	if prev, found, err := s.readLayerDispenser(ctx, layer, def.Name); err == nil && found {
		if overflowTiersPrefixMatches(prev.OverflowTiers, def.OverflowTiers) {
			def.TierEpoch = prev.TierEpoch
		} else {
			def.TierEpoch = prev.TierEpoch + 1
		}
	}

	ct, rep := Compile(def, s.sources)
	if !rep.Valid {
		return DispenserView{}, fmt.Errorf("%w: %s", ErrInvalid, rep.Errors[0].Message)
	}
	def = ct.Def

	// Bump revision first so concurrent writers serialize on the layer revision row.
	newRev := rand.Text()
	revJSON, _ := json.Marshal(newRev)
	if _, err := s.settings.Put(ctx, layer, keyRevision, revJSON); err != nil {
		return DispenserView{}, err
	}

	writeField := func(field string, val any) error {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		_, err = s.settings.Put(ctx, layer, dispenserLeafKey(def.Name, field), raw)
		return err
	}
	if err := writeField("DisplayName", def.DisplayName); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("Segments", def.Segments); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("Period", def.Period); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("Start", def.Start); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("OverflowPolicy", def.OverflowPolicy); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("OverflowTiers", def.OverflowTiers); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("WarningThresholds", def.WarningThresholds); err != nil {
		return DispenserView{}, err
	}
	if err := writeField("TierEpoch", def.TierEpoch); err != nil {
		return DispenserView{}, err
	}

	names, err := s.readLayerIndex(ctx, layer)
	if err != nil {
		return DispenserView{}, err
	}
	if !slices.Contains(names, def.Name) {
		names = append(names, def.Name)
		sort.Strings(names)
		idxJSON, _ := json.Marshal(names)
		if _, err := s.settings.Put(ctx, layer, keyIndex, idxJSON); err != nil {
			return DispenserView{}, err
		}
	}
	// Final revision bump ensures readers observe the complete flattened tree.
	finalRev := rand.Text()
	finalRevJSON, _ := json.Marshal(finalRev)
	if _, err := s.settings.Put(ctx, layer, keyRevision, finalRevJSON); err != nil {
		return DispenserView{}, err
	}

	s.cacheMu.Lock()
	delete(s.cache, layer)
	s.cacheMu.Unlock()

	origin := OriginOwn
	if !hostLayer && layer != globalLayer() {
		if globalMap, err := s.loadLayer(ctx, globalLayer()); err == nil {
			if _, inherited := globalMap[def.Name]; inherited {
				origin = OriginOverridden
			}
		}
	}
	return DispenserView{
		Definition:        def,
		Origin:            origin,
		Capacity:          ct.Capacity(),
		EffectiveCapacity: ct.EffectiveCapacity(),
		StructureHash:     ct.StructureHash(),
	}, nil
}

// DeleteDispenser removes a dispenser definition from the Host or Tenant layer.
// Deleting a Tenant override restores inheritance of any Host definition.
func (s *Service) DeleteDispenser(ctx context.Context, name string, hostLayer bool) error {
	if s == nil || ctx == nil {
		return ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrInvalid
	}
	var layer settings.Layer
	if hostLayer {
		layer = globalLayer()
	} else {
		var err error
		layer, _, err = tenantLayerFromCtx(ctx)
		if err != nil {
			return err
		}
	}

	names, err := s.readLayerIndex(ctx, layer)
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return ErrNotFound
	}

	revJSON, _ := json.Marshal(rand.Text())
	if _, err := s.settings.Put(ctx, layer, keyRevision, revJSON); err != nil {
		return err
	}
	for _, field := range dispenserLeafFields {
		if _, err := s.settings.Delete(ctx, layer, dispenserLeafKey(name, field)); err != nil {
			return err
		}
	}
	nextNames := make([]string, 0, len(names)-1)
	for _, n := range names {
		if n != name {
			nextNames = append(nextNames, n)
		}
	}
	idxJSON, _ := json.Marshal(nextNames)
	if _, err := s.settings.Put(ctx, layer, keyIndex, idxJSON); err != nil {
		return err
	}
	revJSON2, _ := json.Marshal(rand.Text())
	if _, err := s.settings.Put(ctx, layer, keyRevision, revJSON2); err != nil {
		return err
	}

	s.cacheMu.Lock()
	delete(s.cache, layer)
	s.cacheMu.Unlock()
	return nil
}

func (s *Service) resolveEffective(ctx context.Context, name string) (*CompiledTemplate, DispenserOrigin, string, error) {
	tLayer, tenantID, err := tenantLayerFromCtx(ctx)
	if err != nil {
		return nil, "", "", err
	}
	globalMap, err := s.loadLayer(ctx, globalLayer())
	if err != nil {
		return nil, "", "", err
	}
	if tLayer == globalLayer() {
		ct, ok := globalMap[name]
		if !ok {
			return nil, "", "", ErrNotFound
		}
		return ct, OriginOwn, "", nil
	}
	tenantMap, err := s.loadLayer(ctx, tLayer)
	if err != nil {
		return nil, "", "", err
	}
	// Whole-tree replacement: tenant definition completely supersedes host definition.
	if ct, ok := tenantMap[name]; ok {
		origin := OriginOwn
		if _, hasGlobal := globalMap[name]; hasGlobal {
			origin = OriginOverridden
		}
		return ct, origin, tenantID, nil
	}
	if ct, ok := globalMap[name]; ok {
		return ct, OriginInherited, tenantID, nil
	}
	return nil, "", "", ErrNotFound
}

// GetDispenser returns the active effective dispenser view for the current scope.
func (s *Service) GetDispenser(ctx context.Context, name string) (DispenserView, error) {
	if s == nil || ctx == nil {
		return DispenserView{}, ErrInvalid
	}
	ct, origin, _, err := s.resolveEffective(ctx, strings.TrimSpace(name))
	if err != nil {
		return DispenserView{}, err
	}
	return DispenserView{
		Definition:        ct.Def,
		Origin:            origin,
		Capacity:          ct.Capacity(),
		EffectiveCapacity: ct.EffectiveCapacity(),
		StructureHash:     ct.StructureHash(),
	}, nil
}

// ListDispensers returns all visible dispensers for the active scope with
// Origin (own | inherited | overridden).
func (s *Service) ListDispensers(ctx context.Context) ([]DispenserView, error) {
	if s == nil || ctx == nil {
		return nil, ErrInvalid
	}
	tLayer, _, err := tenantLayerFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	globalMap, err := s.loadLayer(ctx, globalLayer())
	if err != nil {
		return nil, err
	}
	var tenantMap map[string]*CompiledTemplate
	if tLayer != globalLayer() {
		tenantMap, err = s.loadLayer(ctx, tLayer)
		if err != nil {
			return nil, err
		}
	}

	nameSet := map[string]struct{}{}
	for n := range globalMap {
		nameSet[n] = struct{}{}
	}
	for n := range tenantMap {
		nameSet[n] = struct{}{}
	}
	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)

	out := make([]DispenserView, 0, len(names))
	for _, n := range names {
		var ct *CompiledTemplate
		var origin DispenserOrigin
		if tCT, inTenant := tenantMap[n]; inTenant {
			ct = tCT
			if _, inGlobal := globalMap[n]; inGlobal {
				origin = OriginOverridden
			} else {
				origin = OriginOwn
			}
		} else {
			ct = globalMap[n]
			if tLayer == globalLayer() {
				origin = OriginOwn
			} else {
				origin = OriginInherited
			}
		}
		out = append(out, DispenserView{
			Definition:        ct.Def,
			Origin:            origin,
			Capacity:          ct.Capacity(),
			EffectiveCapacity: ct.EffectiveCapacity(),
			StructureHash:     ct.StructureHash(),
		})
	}
	return out, nil
}

func (s *Service) resolveLocalTime(ctx context.Context, tenantID string) time.Time {
	now := s.now().UTC()
	loc := i18n.TimezoneFromContext(ctx)
	if (loc == nil || loc == time.UTC) && s.i18nMgr != nil && tenantID != "" {
		if tLoc, err := s.i18nMgr.ResolveTenantTimezone(ctx, tenantID); err == nil && tLoc != nil {
			loc = tLoc
		}
	}
	if loc == nil {
		loc = time.UTC
	}
	return now.In(loc)
}

// Next issues one serial number for dispenser name inside the caller's writable
// transactional UOW.
func (s *Service) Next(ctx context.Context, name string, inputs map[string]string) (string, error) {
	codes, err := s.NextBatch(ctx, name, inputs, 1)
	if err != nil {
		return "", err
	}
	return codes[0], nil
}

// NextBatch issues count consecutive serial numbers inside the caller's
// writable transactional UOW, seamlessly crossing OverflowTier boundaries and
// enqueuing CapacityWarningEvent into events/local when crossing configured
// WarningThresholds.
func (s *Service) NextBatch(ctx context.Context, name string, inputs map[string]string, count int64) ([]string, error) {
	if s == nil || ctx == nil || count <= 0 {
		return nil, ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoundary, err)
	}
	activeUOW, ok := uow.Current(ctx)
	if !ok || !activeUOW.Options().Transactional {
		return nil, fmt.Errorf("%w: transactional writable UOW required", ErrBoundary)
	}

	ct, _, tenantID, err := s.resolveEffective(ctx, strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}

	fieldTexts := make(map[string]string, len(ct.fieldSources))
	keyValues := make(map[string]string, len(ct.keyFields))
	for _, src := range ct.fieldSources {
		val, err := s.sources.Resolve(ctx, src, inputs)
		if err != nil {
			return nil, err
		}
		fieldTexts[src] = val.Text
		keyValues[src] = val.Key
	}

	localTime := s.resolveLocalTime(ctx, tenantID)
	counterKey := ct.CounterKey(keyValues)
	periodKey := ct.PeriodKey(localTime)

	batch, err := s.counter.NextBatch(ctx, counterKey, periodKey, count)
	if err != nil {
		return nil, err
	}

	startOffset := batch.Start - 1
	endOffset := batch.End - 1

	out := make([]string, 0, count)
	lastTier := 0
	for off := startOffset; off <= endOffset; off++ {
		code, tierIdx, err := ct.Render(off, localTime, fieldTexts)
		if err != nil {
			return nil, err
		}
		out = append(out, code)
		lastTier = tierIdx
	}

	if s.localBus != nil && len(ct.thresholds) > 0 && ct.effectiveCapacity > 0 {
		usedBefore := startOffset
		usedAfter := endOffset + 1
		for _, pct := range ct.thresholds {
			// Ceiling threshold: ceil(effectiveCapacity * pct / 100), minimum 1.
			thresholdUsed := (ct.effectiveCapacity*int64(pct) + 99) / 100
			if thresholdUsed < 1 {
				thresholdUsed = 1
			}
			if usedBefore < thresholdUsed && usedAfter >= thresholdUsed {
				ev := CapacityWarningEvent{
					Dispenser:         ct.Def.Name,
					TenantID:          tenantID,
					Used:              usedAfter,
					EffectiveCapacity: ct.effectiveCapacity,
					Percent:           pct,
					TierIndex:         lastTier,
				}
				if err := s.localBus.Enqueue(ctx, ev); err != nil {
					return nil, err
				}
			}
		}
	}

	return out, nil
}
