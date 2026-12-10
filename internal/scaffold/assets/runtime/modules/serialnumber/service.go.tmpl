package serialnumber

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	keyRevision      = "SerialNumber:Revision"
	keyIndex         = "SerialNumber:Index"
	writingRevPrefix = "writing:"

	// MaxBatchSize caps the number of serial numbers allocated in one NextBatch call.
	MaxBatchSize int64 = 10000
)

func dispenserLeafKey(name, field string) string {
	return "SerialNumber:Dispensers:" + name + ":" + field
}

func dispenserMaxEpochKey(name string) string {
	return "SerialNumber:MaxEpoch:" + name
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
	corrupt    map[string]string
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
	clock    clock.Clock

	writeMu sync.Mutex
	cacheMu sync.RWMutex
	cache   map[settings.Layer]*cachedLayer
}

func (s *Service) now() time.Time { return clock.Effective(s.clock).Now().UTC() }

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
func WithClock(c clock.Clock) Option {
	return func(s *Service) {
		if c != nil {
			s.clock = c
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
		cache:    make(map[settings.Layer]*cachedLayer),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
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

func readLayerIndexWith(ctx context.Context, st SettingsStore, layer settings.Layer) ([]string, error) {
	snap, err := st.ReadDetailed(ctx, []settings.Layer{layer}, keyIndex)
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

func readLayerDispenserWith(ctx context.Context, st SettingsStore, layer settings.Layer, name string) (Definition, bool, error) {
	segSnap, err := st.ReadDetailed(ctx, []settings.Layer{layer}, dispenserLeafKey(name, "Segments"))
	if err != nil {
		return Definition{}, false, err
	}
	segRaw, ok := segSnap.ByLayer[layer]
	if !ok {
		return Definition{}, false, nil
	}
	def := Definition{Name: name}
	if err := json.Unmarshal(segRaw, &def.Segments); err != nil {
		return Definition{}, true, fmt.Errorf("%w: %s.Segments: %v", ErrCorruptDefinition, name, err)
	}

	leafReads := []struct {
		field string
		dest  any
	}{
		{"DisplayName", &def.DisplayName},
		{"Period", &def.Period},
		{"Start", &def.Start},
		{"OverflowPolicy", &def.OverflowPolicy},
		{"OverflowTiers", &def.OverflowTiers},
		{"WarningThresholds", &def.WarningThresholds},
		{"TierEpoch", &def.TierEpoch},
	}
	for _, lr := range leafReads {
		snap, err := st.ReadDetailed(ctx, []settings.Layer{layer}, dispenserLeafKey(name, lr.field))
		if err != nil {
			return Definition{}, false, err
		}
		if raw, exists := snap.ByLayer[layer]; exists && len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, lr.dest); err != nil {
				return Definition{}, true, fmt.Errorf("%w: %s.%s: %v", ErrCorruptDefinition, name, lr.field, err)
			}
		}
	}
	return def, true, nil
}

func readLayerMaxEpochWith(ctx context.Context, st SettingsStore, layer settings.Layer, name string) (int, bool, error) {
	snap, err := st.ReadDetailed(ctx, []settings.Layer{layer}, dispenserMaxEpochKey(name))
	if err != nil {
		return 0, false, err
	}
	raw, ok := snap.ByLayer[layer]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return 0, false, nil
	}
	var epoch int
	if err := json.Unmarshal(raw, &epoch); err != nil {
		return 0, false, err
	}
	return epoch, true, nil
}

func (s *Service) loadLayer(ctx context.Context, layer settings.Layer) (map[string]*CompiledTemplate, map[string]string, error) {
	const maxSeqlockAttempts = 3
	for attempt := 0; attempt < maxSeqlockAttempts; attempt++ {
		rev1, err := s.readLayerRevision(ctx, layer)
		if err != nil {
			return nil, nil, err
		}
		if !strings.HasPrefix(rev1, writingRevPrefix) {
			s.cacheMu.RLock()
			if cl, ok := s.cache[layer]; ok && cl.revision == rev1 {
				res, corrupt := cl.dispensers, cl.corrupt
				s.cacheMu.RUnlock()
				return res, corrupt, nil
			}
			s.cacheMu.RUnlock()
		}

		names, err := readLayerIndexWith(ctx, s.settings, layer)
		if err != nil {
			return nil, nil, err
		}
		loaded := make(map[string]*CompiledTemplate, len(names))
		var corrupt map[string]string
		recordCorrupt := func(name, msg string) {
			if corrupt == nil {
				corrupt = map[string]string{}
			}
			corrupt[name] = msg
		}
		for _, name := range names {
			def, found, err := readLayerDispenserWith(ctx, s.settings, layer, name)
			if err != nil {
				if errors.Is(err, ErrCorruptDefinition) {
					recordCorrupt(name, err.Error())
					continue
				}
				return nil, nil, err
			}
			if !found {
				recordCorrupt(name, "missing segments definition")
				continue
			}
			ct, rep := Compile(def, s.sources)
			if !rep.Valid {
				msg := "invalid dispenser definition"
				if len(rep.Errors) > 0 && rep.Errors[0].Message != "" {
					msg = rep.Errors[0].Message
				}
				recordCorrupt(name, msg)
				continue
			}
			loaded[name] = ct
		}

		rev2, err := s.readLayerRevision(ctx, layer)
		if err != nil {
			return nil, nil, err
		}
		if rev1 == rev2 && !strings.HasPrefix(rev1, writingRevPrefix) {
			s.cacheMu.Lock()
			s.cache[layer] = &cachedLayer{revision: rev1, dispensers: loaded, corrupt: corrupt}
			s.cacheMu.Unlock()
			return loaded, corrupt, nil
		}
	}
	return nil, nil, fmt.Errorf("%w: unstable settings revision for layer", ErrConcurrentModification)
}

func (s *Service) computeNextTierEpochWith(ctx context.Context, st SettingsStore, layer settings.Layer, def Definition) (tierEpoch, prevMax int, hasMax bool, err error) {
	prev, found, err := readLayerDispenserWith(ctx, st, layer, def.Name)
	if err != nil {
		return 0, 0, false, err
	}
	prevMax, hasMax, err = readLayerMaxEpochWith(ctx, st, layer, def.Name)
	if err != nil {
		return 0, 0, false, err
	}
	if found {
		if overflowTiersPrefixMatches(prev.OverflowTiers, def.OverflowTiers) {
			return prev.TierEpoch, prevMax, hasMax, nil
		}
		base := prev.TierEpoch
		if hasMax && prevMax > base {
			base = prevMax
		}
		return base + 1, prevMax, hasMax, nil
	}

	var prevGlobal Definition
	var foundGlobal bool
	var globalMax int
	var hasGlobalMax bool
	if layer != globalLayer() {
		prevGlobal, foundGlobal, err = readLayerDispenserWith(ctx, st, globalLayer(), def.Name)
		if err != nil {
			return 0, 0, false, err
		}
		globalMax, hasGlobalMax, err = readLayerMaxEpochWith(ctx, st, globalLayer(), def.Name)
		if err != nil {
			return 0, 0, false, err
		}
	}

	switch {
	case hasMax:
		base := prevMax
		if foundGlobal && prevGlobal.TierEpoch > base {
			base = prevGlobal.TierEpoch
		}
		if hasGlobalMax && globalMax > base {
			base = globalMax
		}
		return base + 1, prevMax, hasMax, nil
	case foundGlobal:
		if overflowTiersPrefixMatches(prevGlobal.OverflowTiers, def.OverflowTiers) {
			return prevGlobal.TierEpoch, prevMax, hasMax, nil
		}
		base := prevGlobal.TierEpoch
		if hasGlobalMax && globalMax > base {
			base = globalMax
		}
		return base + 1, prevMax, hasMax, nil
	case hasGlobalMax:
		return globalMax + 1, prevMax, hasMax, nil
	default:
		return 0, prevMax, hasMax, nil
	}
}

func (s *Service) runSettingsWrite(ctx context.Context, fn func(st SettingsStore, transactional bool) error) error {
	if ap, ok := s.settings.(settings.AtomicProvider); ok {
		return ap.RunAtomic(ctx, func(tx settings.WritableProvider) error {
			return fn(tx, true)
		})
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return fn(s.settings, false)
}

// SaveDispenser validates and persists def as flattened keys in either the
// Host (Global) layer or the active Tenant layer. Pure tail-appends of disjoint
// OverflowTiers preserve TierEpoch & StructureHash for zero-downtime expansion;
// modifying existing OverflowTiers bumps TierEpoch to isolate the new sequence.
// When the backing SettingsStore implements settings.AtomicProvider (such as
// settings/database.Store or settings.MemoryProvider), all reads and writes
// execute in one cross-node serialized transaction with full rollback on error.
func (s *Service) SaveDispenser(ctx context.Context, def Definition, hostLayer bool) (DispenserView, error) {
	if s == nil || ctx == nil {
		return DispenserView{}, ErrInvalid
	}
	tLayer, _, err := tenantLayerFromCtx(ctx)
	if err != nil {
		return DispenserView{}, err
	}
	layer := tLayer
	if hostLayer {
		layer = globalLayer()
	}

	def.Name = strings.TrimSpace(def.Name)
	def.TierEpoch = 0
	if !validDispenserName.MatchString(def.Name) {
		return DispenserView{}, fmt.Errorf("%w: dispenser name must match ^[A-Za-z0-9_-]{1,64}$", ErrInvalid)
	}

	var ct *CompiledTemplate
	if err := s.runSettingsWrite(ctx, func(st SettingsStore, transactional bool) error {
		tierEpoch, prevMax, hasMax, err := s.computeNextTierEpochWith(ctx, st, layer, def)
		if err != nil {
			return err
		}
		def.TierEpoch = tierEpoch

		compiled, rep := Compile(def, s.sources)
		if !rep.Valid {
			return fmt.Errorf("%w: %s", ErrInvalid, rep.Errors[0].Message)
		}
		ct = compiled
		def = ct.Def

		if !transactional {
			// Mark layer revision as in-flight for non-transactional stores so
			// concurrent readers detect mutation and fail closed.
			writingRevJSON, _ := json.Marshal(writingRevPrefix + rand.Text())
			if _, err := st.Put(ctx, layer, keyRevision, writingRevJSON); err != nil {
				return err
			}
		}

		leafWrites := []struct {
			field string
			val   any
		}{
			{"DisplayName", def.DisplayName},
			{"Segments", def.Segments},
			{"Period", def.Period},
			{"Start", def.Start},
			{"OverflowPolicy", def.OverflowPolicy},
			{"OverflowTiers", def.OverflowTiers},
			{"WarningThresholds", def.WarningThresholds},
			{"TierEpoch", def.TierEpoch},
		}
		for _, lw := range leafWrites {
			raw, err := json.Marshal(lw.val)
			if err != nil {
				return err
			}
			if _, err := st.Put(ctx, layer, dispenserLeafKey(def.Name, lw.field), raw); err != nil {
				return err
			}
		}
		if !hasMax || def.TierEpoch > prevMax {
			rawMax, _ := json.Marshal(def.TierEpoch)
			if _, err := st.Put(ctx, layer, dispenserMaxEpochKey(def.Name), rawMax); err != nil {
				return err
			}
		}

		names, err := readLayerIndexWith(ctx, st, layer)
		if err != nil {
			return err
		}
		if !slices.Contains(names, def.Name) {
			names = append(names, def.Name)
			sort.Strings(names)
			idxJSON, _ := json.Marshal(names)
			if _, err := st.Put(ctx, layer, keyIndex, idxJSON); err != nil {
				return err
			}
		}
		// Final committed revision bump ensures readers observe the complete flattened tree.
		finalRevJSON, _ := json.Marshal(rand.Text())
		if _, err := st.Put(ctx, layer, keyRevision, finalRevJSON); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return DispenserView{}, err
	}

	s.cacheMu.Lock()
	delete(s.cache, layer)
	s.cacheMu.Unlock()

	origin := OriginOwn
	if !hostLayer && layer != globalLayer() {
		if globalMap, _, err := s.loadLayer(ctx, globalLayer()); err == nil {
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
	tLayer, _, err := tenantLayerFromCtx(ctx)
	if err != nil {
		return err
	}
	layer := tLayer
	if hostLayer {
		layer = globalLayer()
	}

	if err := s.runSettingsWrite(ctx, func(st SettingsStore, transactional bool) error {
		names, err := readLayerIndexWith(ctx, st, layer)
		if err != nil {
			return err
		}
		if !slices.Contains(names, name) {
			return ErrNotFound
		}

		// Preserve monotonic high-water TierEpoch across delete so recreating the
		// same dispenser name never collides with a previously consumed sequence counter.
		// If the existing definition is corrupt, still allow deleting it while preserving curMax.
		prev, foundPrev, err := readLayerDispenserWith(ctx, st, layer, name)
		if err != nil {
			if !errors.Is(err, ErrCorruptDefinition) {
				return err
			}
			foundPrev = false
		}
		curMax, hasMax, err := readLayerMaxEpochWith(ctx, st, layer, name)
		if err != nil {
			return err
		}
		if foundPrev && (!hasMax || prev.TierEpoch > curMax) {
			rawMax, _ := json.Marshal(prev.TierEpoch)
			if _, err := st.Put(ctx, layer, dispenserMaxEpochKey(name), rawMax); err != nil {
				return err
			}
		}

		if !transactional {
			revJSON, _ := json.Marshal(writingRevPrefix + rand.Text())
			if _, err := st.Put(ctx, layer, keyRevision, revJSON); err != nil {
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
		if _, err := st.Put(ctx, layer, keyIndex, idxJSON); err != nil {
			return err
		}
		for _, field := range dispenserLeafFields {
			if _, err := st.Delete(ctx, layer, dispenserLeafKey(name, field)); err != nil {
				return err
			}
		}
		revJSON2, _ := json.Marshal(rand.Text())
		if _, err := st.Put(ctx, layer, keyRevision, revJSON2); err != nil {
			return err
		}
		return nil
	}); err != nil {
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
	globalMap, globalCorrupt, err := s.loadLayer(ctx, globalLayer())
	if err != nil {
		return nil, "", "", err
	}
	if tLayer == globalLayer() {
		if msg, bad := globalCorrupt[name]; bad {
			return nil, "", "", fmt.Errorf("%w: %s: %s", ErrCorruptDefinition, name, msg)
		}
		ct, ok := globalMap[name]
		if !ok {
			return nil, "", "", ErrNotFound
		}
		return ct, OriginOwn, "", nil
	}
	tenantMap, tenantCorrupt, err := s.loadLayer(ctx, tLayer)
	if err != nil {
		return nil, "", "", err
	}
	// Fail closed: an invalid/corrupted tenant override MUST NOT silently fall back to Host Global.
	if msg, bad := tenantCorrupt[name]; bad {
		return nil, "", "", fmt.Errorf("%w: %s: %s", ErrCorruptDefinition, name, msg)
	}
	// Whole-tree replacement: tenant definition completely supersedes host definition.
	if ct, ok := tenantMap[name]; ok {
		origin := OriginOwn
		if _, hasGlobal := globalMap[name]; hasGlobal {
			origin = OriginOverridden
		}
		return ct, origin, tenantID, nil
	}
	if msg, bad := globalCorrupt[name]; bad {
		return nil, "", "", fmt.Errorf("%w: %s: %s", ErrCorruptDefinition, name, msg)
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
	globalMap, _, err := s.loadLayer(ctx, globalLayer())
	if err != nil {
		return nil, err
	}
	var tenantMap map[string]*CompiledTemplate
	var tenantCorrupt map[string]string
	if tLayer != globalLayer() {
		tenantMap, tenantCorrupt, err = s.loadLayer(ctx, tLayer)
		if err != nil {
			return nil, err
		}
	}

	nameSet := map[string]struct{}{}
	for n := range globalMap {
		if _, badTenant := tenantCorrupt[n]; badTenant {
			continue
		}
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
	if s == nil || ctx == nil || count <= 0 || count > MaxBatchSize {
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
	if ct.Def.OverflowPolicy != OverflowWrap && endOffset >= ct.effectiveCapacity {
		return nil, fmt.Errorf("%w: dispenser %q exhausted effective capacity %d", ErrOverflow, ct.Def.Name, ct.effectiveCapacity)
	}

	out := make([]string, 0, count)
	lastTier := 0
	for i := int64(0); i < count; i++ {
		code, tierIdx, err := ct.Render(startOffset+i, localTime, fieldTexts)
		if err != nil {
			return nil, err
		}
		out = append(out, code)
		lastTier = tierIdx
	}

	if s.localBus != nil && len(ct.thresholds) > 0 && ct.effectiveCapacity > 0 {
		usedBefore := startOffset
		usedAfter := endOffset + 1
		q, r := ct.effectiveCapacity/100, ct.effectiveCapacity%100
		for _, pct := range ct.thresholds {
			// Overflow-safe ceiling threshold: ceil(effectiveCapacity * pct / 100), minimum 1.
			thresholdUsed := q*int64(pct) + (r*int64(pct)+99)/100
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
