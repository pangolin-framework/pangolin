// Package i18n provides runtime localization built on kernel/vfs with
// Module-DAG virtual-path merging, resource inheritance, BCP-47 Accept-Language
// negotiation, DB system/tenant dynamic overrides, cache invalidation, and
// tenant IANA timezone resolution.
package i18n

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"golang.org/x/text/language"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrInvalid indicates invalid i18n configuration, resource, locale, or timezone.
	ErrInvalid = errors.New("I18N_INVALID")
	// ErrCycle indicates a circular resource inheritance chain.
	ErrCycle = errors.New("I18N_RESOURCE_CYCLE")
	// ErrNotFound indicates a requested resource or key does not exist.
	ErrNotFound = errors.New("I18N_NOT_FOUND")
)

var (
	localeVar   = ambient.New[string]()
	timezoneVar = ambient.New[*time.Location]()
)

// WithLocale installs locale on ctx via an immutable ambient chain.
func WithLocale(ctx context.Context, locale string) context.Context {
	return localeVar.With(ctx, NormalizeLocale(locale))
}

// LocaleFromContext returns the active locale bound on ctx.
func LocaleFromContext(ctx context.Context) (string, bool) {
	return localeVar.Current(ctx)
}

// WithTimezone installs an IANA *time.Location on ctx.
func WithTimezone(ctx context.Context, loc *time.Location) context.Context {
	if loc == nil {
		loc = time.UTC
	}
	return timezoneVar.With(ctx, loc)
}

// TimezoneFromContext returns the active *time.Location on ctx, defaulting to UTC.
func TimezoneFromContext(ctx context.Context) *time.Location {
	if loc, ok := timezoneVar.Current(ctx); ok && loc != nil {
		return loc
	}
	return time.UTC
}

// ParseLocation validates and loads an IANA timezone name (e.g. "Asia/Taipei",
// "America/New_York", "UTC") using Go's embedded time/tzdata database.
func ParseLocation(iana string) (*time.Location, error) {
	s := strings.TrimSpace(iana)
	if s == "" || strings.EqualFold(s, "Local") {
		return nil, fmt.Errorf("%w: invalid timezone %q", ErrInvalid, iana)
	}
	loc, err := time.LoadLocation(s)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid timezone %q: %v", ErrInvalid, iana, err)
	}
	return loc, nil
}

// NormalizeLocale canonicalizes a BCP-47 tag (e.g. "zh_TW" -> "zh-TW", "en-us" -> "en-US").
func NormalizeLocale(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	tag, err := language.Parse(s)
	if err != nil {
		return strings.ReplaceAll(s, "_", "-")
	}
	return tag.String()
}

// FallbackChain returns the ordered locale fallback chain from most specific
// to most general (e.g. "zh-Hant-TW" -> ["zh-Hant-TW", "zh-Hant", "zh", defaultLocale]).
func FallbackChain(locale, defaultLocale string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 5)
	add := func(s string) {
		s = NormalizeLocale(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	norm := NormalizeLocale(locale)
	add(norm)
	if tag, err := language.Parse(norm); err == nil {
		for p := tag.Parent(); p != language.Und; p = p.Parent() {
			add(p.String())
		}
	}
	// Also strip dash segments progressively for custom subtags.
	cur := norm
	for idx := strings.LastIndexByte(cur, '-'); idx > 0; idx = strings.LastIndexByte(cur, '-') {
		cur = cur[:idx]
		add(cur)
	}
	add(defaultLocale)
	return out
}

// Resource declares one module's localization namespace in the VFS overlay.
type Resource struct {
	Name          string   // Unique resource name, e.g. "identity", "bookstore"
	VirtualPath   string   // VFS directory holding <locale>.json files, e.g. "locales/identity"
	DefaultLocale string   // Default fallback locale for this resource (defaults to manager default)
	BaseResources []string // Optional inherited resource names (searched when key absent here)
}

// Override represents one dynamic system (TenantID == "") or tenant override entry.
type Override struct {
	TenantID string
	Resource string
	Locale   string
	Key      string
	Value    string
	Version  int64
}

// OverrideStore persists dynamic system/tenant translation overrides and
// per-tenant IANA timezone settings.
type OverrideStore interface {
	Version(ctx context.Context) (int64, error)
	ListOverrides(ctx context.Context, tenantID string) ([]Override, error)
	SetOverride(ctx context.Context, o Override) error
	DeleteOverride(ctx context.Context, tenantID, resource, locale, key string) error
	GetTenantTimezone(ctx context.Context, tenantID string) (string, bool, error)
	SetTenantTimezone(ctx context.Context, tenantID, timezone string) error
}

// MissingTranslation reports a translation key defined in the default locale
// that is missing from another required locale.
type MissingTranslation struct {
	Resource string
	Locale   string
	Key      string
}

// Manager merges VFS localization layers across modules, applies resource
// inheritance and locale fallback chains, negotiates BCP-47 Accept-Language
// headers, and overlays DB system/tenant overrides with versioned caching.
type Manager struct {
	defaultLocale string
	supported     []string
	matcher       language.Matcher
	resources     map[string]Resource
	// staticTexts[resource][locale][key] = value (merged from VFS in Module DAG order)
	staticTexts map[string]map[string]map[string]string
	store       OverrideStore
	cache       kcache.Store
	cacheTTL    time.Duration
	cacheOpts   []CachedOverrideStoreOption
	cacheErr    error
	clock       clock.Clock

	mu            sync.RWMutex
	overrideVer   int64
	invalidateGen uint64
	// overrides[tenantID][resource][locale][key] = value (tenantID == "" for system)
	overrides map[string]map[string]map[string]map[string]string
	tzCache   map[string]*time.Location
}

// ManagerOption customizes Manager.
type ManagerOption func(*Manager)

// WithOverrideStore attaches a persistent DB override & tenant timezone store.
func WithOverrideStore(store OverrideStore) ManagerOption {
	return func(m *Manager) { m.store = store }
}

// WithCache attaches a shared kernel/cache.Store to cache DB override versions
// and tenant timezones across requests and nodes.
func WithCache(store kcache.Store, ttl time.Duration, opts ...CachedOverrideStoreOption) ManagerOption {
	return func(m *Manager) {
		m.cache = kcache.Effective(store)
		if ttl < 0 {
			m.cacheErr = fmt.Errorf("%w: cache TTL must not be negative", ErrInvalid)
			return
		}
		if ttl > 0 {
			m.cacheTTL = ttl
		}
		m.cacheOpts = append([]CachedOverrideStoreOption(nil), opts...)
	}
}

// WithClock attaches an optional clock.Clock on Manager.
func WithClock(clk clock.Clock) ManagerOption {
	return func(m *Manager) {
		if clk != nil {
			m.clock = clk
		}
	}
}

// NewManager builds a localization Manager from a VFS overlay, default locale,
// supported locales list, and resource definitions.
func NewManager(overlay *vfs.Overlay, defaultLocale string, supportedLocales []string, resources []Resource, opts ...ManagerOption) (*Manager, error) {
	defLoc := NormalizeLocale(defaultLocale)
	if defLoc == "" {
		return nil, fmt.Errorf("%w: default locale required", ErrInvalid)
	}
	sup := make([]string, 0, len(supportedLocales)+1)
	seenLoc := map[string]struct{}{}
	addSup := func(l string) {
		n := NormalizeLocale(l)
		if n == "" {
			return
		}
		if _, ok := seenLoc[n]; !ok {
			seenLoc[n] = struct{}{}
			sup = append(sup, n)
		}
	}
	addSup(defLoc)
	for _, l := range supportedLocales {
		addSup(l)
	}
	tags := make([]language.Tag, 0, len(sup))
	for _, l := range sup {
		tag, err := language.Parse(l)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid supported locale %q: %v", ErrInvalid, l, err)
		}
		tags = append(tags, tag)
	}

	m := &Manager{
		defaultLocale: defLoc,
		supported:     sup,
		matcher:       language.NewMatcher(tags),
		resources:     make(map[string]Resource, len(resources)),
		staticTexts:   make(map[string]map[string]map[string]string, len(resources)),
		overrideVer:   -1,
		overrides:     make(map[string]map[string]map[string]map[string]string),
		tzCache:       make(map[string]*time.Location),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.cacheErr != nil {
		return nil, m.cacheErr
	}
	if len(m.cacheOpts) > 0 {
		var probe CachedOverrideStore
		for _, opt := range m.cacheOpts {
			if opt == nil {
				return nil, fmt.Errorf("%w: nil cache option", ErrInvalid)
			}
			if err := opt(&probe); err != nil {
				return nil, err
			}
		}
	}
	m.clock = clock.Effective(m.clock)
	if m.cache != nil && kcache.BackendOf(m.cache) != "nop" && m.store != nil {
		if _, already := m.store.(*CachedOverrideStore); !already {
			var copts []CachedOverrideStoreOption
			if m.cacheTTL > 0 {
				copts = append(copts, WithOverrideCacheTTL(m.cacheTTL))
			}
			copts = append(copts, m.cacheOpts...)
			wrapped, err := NewCachedOverrideStore(m.store, m.cache, copts...)
			if err != nil {
				return nil, err
			}
			m.store = wrapped
		}
	}

	for _, r := range resources {
		if strings.TrimSpace(r.Name) != r.Name || r.Name == "" {
			return nil, fmt.Errorf("%w: invalid resource name %q", ErrInvalid, r.Name)
		}
		if _, dup := m.resources[r.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate resource %q", ErrInvalid, r.Name)
		}
		if strings.TrimSpace(r.DefaultLocale) == "" {
			r.DefaultLocale = defLoc
		} else {
			norm := NormalizeLocale(r.DefaultLocale)
			if _, err := language.Parse(norm); err != nil {
				return nil, fmt.Errorf("%w: invalid resource %q default locale %q: %v", ErrInvalid, r.Name, r.DefaultLocale, err)
			}
			r.DefaultLocale = norm
		}
		r.BaseResources = slices.Clone(r.BaseResources)
		m.resources[r.Name] = r
		m.staticTexts[r.Name] = make(map[string]map[string]string)
	}

	// Validate inheritance graph (missing targets & cycles).
	if err := m.validateInheritance(); err != nil {
		return nil, err
	}

	// Load and merge VFS JSON files in Module DAG order for every resource & locale
	// (including each resource's own DefaultLocale even if outside supportedLocales).
	if overlay != nil {
		for name, res := range m.resources {
			if strings.TrimSpace(res.VirtualPath) == "" {
				continue
			}
			localesToLoad := m.supported
			if !slices.Contains(localesToLoad, res.DefaultLocale) {
				localesToLoad = append(slices.Clone(m.supported), res.DefaultLocale)
			}
			for _, loc := range localesToLoad {
				filePath := path.Join(res.VirtualPath, loc+".json")
				layers, err := overlay.ReadAll(filePath)
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						continue
					}
					return nil, fmt.Errorf("%w: read %s: %v", ErrInvalid, filePath, err)
				}
				merged := make(map[string]string)
				for _, layer := range layers {
					kv, err := parseLocaleJSON(layer.Data)
					if err != nil {
						return nil, fmt.Errorf("%w: parse %s (layer %s): %v", ErrInvalid, filePath, layer.Layer, err)
					}
					for k, v := range kv {
						merged[k] = v
					}
				}
				if len(merged) > 0 {
					m.staticTexts[name][loc] = merged
				}
			}
		}
	}
	return m, nil
}

func parseLocaleJSON(data []byte) (map[string]string, error) {
	// Support both flat {"key": "value"} and structured {"texts": {"key": "value"}}.
	var structured struct {
		Texts map[string]string `json:"texts"`
	}
	if err := json.Unmarshal(data, &structured); err == nil && structured.Texts != nil {
		return structured.Texts, nil
	}
	var flat map[string]string
	if err := json.Unmarshal(data, &flat); err != nil {
		return nil, err
	}
	return flat, nil
}

func (m *Manager) validateInheritance() error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(m.resources))
	var dfs func(name string) error
	dfs = func(name string) error {
		state[name] = visiting
		for _, base := range m.resources[name].BaseResources {
			if _, ok := m.resources[base]; !ok {
				return fmt.Errorf("%w: resource %q inherits unknown base %q", ErrInvalid, name, base)
			}
			if state[base] == visiting {
				return fmt.Errorf("%w: %s -> %s", ErrCycle, name, base)
			}
			if state[base] == unvisited {
				if err := dfs(base); err != nil {
					return err
				}
			}
		}
		state[name] = visited
		return nil
	}
	for name := range m.resources {
		if state[name] == unvisited {
			if err := dfs(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// Negotiate matches an HTTP Accept-Language header against the manager's
// supported locales using BCP-47 language matching.
func (m *Manager) Negotiate(acceptLanguage string) string {
	if strings.TrimSpace(acceptLanguage) == "" {
		return m.defaultLocale
	}
	tags, _, err := language.ParseAcceptLanguage(acceptLanguage)
	if err != nil || len(tags) == 0 {
		return m.defaultLocale
	}
	_, idx, conf := m.matcher.Match(tags...)
	if conf == language.No || idx < 0 || idx >= len(m.supported) {
		return m.defaultLocale
	}
	return m.supported[idx]
}

// SupportedLocales returns a copy of the configured locales list.
func (m *Manager) SupportedLocales() []string {
	return slices.Clone(m.supported)
}

// DefaultLocale returns the manager's default locale.
func (m *Manager) DefaultLocale() string {
	return m.defaultLocale
}

// Keys returns all defined "resource:key" pairs across all registered resources
// (useful for archguard.Config.DefinedI18nKeys static verification).
func (m *Manager) Keys() []string {
	set := map[string]struct{}{}
	for resName, locales := range m.staticTexts {
		for _, kv := range locales {
			for k := range kv {
				set[resName+":"+k] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CheckCompleteness inspects every resource and reports keys defined in the
// resource's DefaultLocale that are missing from any of targetLocales (defaults
// to all SupportedLocales when omitted).
func (m *Manager) CheckCompleteness(targetLocales ...string) []MissingTranslation {
	locales := targetLocales
	if len(locales) == 0 {
		locales = m.supported
	}
	var missing []MissingTranslation
	resNames := make([]string, 0, len(m.resources))
	for name := range m.resources {
		resNames = append(resNames, name)
	}
	sort.Strings(resNames)
	for _, resName := range resNames {
		res := m.resources[resName]
		defKeys := m.staticTexts[resName][res.DefaultLocale]
		if len(defKeys) == 0 {
			continue
		}
		keys := make([]string, 0, len(defKeys))
		for k := range defKeys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, loc := range locales {
			normLoc := NormalizeLocale(loc)
			if normLoc == res.DefaultLocale {
				continue
			}
			locMap := m.staticTexts[resName][normLoc]
			for _, k := range keys {
				if _, ok := locMap[k]; !ok {
					missing = append(missing, MissingTranslation{
						Resource: resName,
						Locale:   normLoc,
						Key:      k,
					})
				}
			}
		}
	}
	return missing
}

// Invalidate clears cached dynamic overrides and tenant timezones so subsequent
// lookups reload fresh values from OverrideStore.
func (m *Manager) Invalidate() {
	m.mu.Lock()
	m.invalidateGen++
	m.overrideVer = -1
	m.overrides = make(map[string]map[string]map[string]map[string]string)
	m.tzCache = make(map[string]*time.Location)
	cacheStore := m.cache
	m.mu.Unlock()
	if cacheStore != nil && kcache.BackendOf(cacheStore) != "nop" {
		if k, err := i18nGlobalVerEpochKey(); err == nil {
			_ = cacheStore.Delete(context.Background(), k)
		}
	}
}

func buildOverrideBucket(list []Override) map[string]map[string]map[string]string {
	bucket := make(map[string]map[string]map[string]string)
	for _, o := range list {
		loc := NormalizeLocale(o.Locale)
		if bucket[o.Resource] == nil {
			bucket[o.Resource] = make(map[string]map[string]string)
		}
		if bucket[o.Resource][loc] == nil {
			bucket[o.Resource][loc] = make(map[string]string)
		}
		bucket[o.Resource][loc][o.Key] = o.Value
	}
	return bucket
}

func (m *Manager) ensureOverrides(ctx context.Context, tenantID string) error {
	if m.store == nil {
		return nil
	}
	m.mu.RLock()
	startGen := m.invalidateGen
	m.mu.RUnlock()

	ver, err := m.store.Version(ctx)
	if err != nil {
		return err
	}

	m.mu.RLock()
	curVer := m.overrideVer
	curGen := m.invalidateGen
	_, hasSys := m.overrides[""]
	_, hasTenant := m.overrides[tenantID]
	m.mu.RUnlock()

	if curGen == startGen && ver <= curVer && hasSys && (tenantID == "" || hasTenant) {
		return nil
	}
	if ver < curVer && curGen == startGen {
		// Another goroutine already advanced the cache to a newer version; do not
		// regress to an older version snapshot.
		return nil
	}

	// Determine which buckets to fetch completely OUTSIDE m.mu.Lock().
	versionAdvancing := ver > curVer || curGen != startGen
	needSys := versionAdvancing || !hasSys
	needTenant := tenantID != "" && (versionAdvancing || !hasTenant)

	var sysBucket map[string]map[string]map[string]string
	var tenantBucket map[string]map[string]map[string]string
	if needSys {
		list, err := m.store.ListOverrides(ctx, "")
		if err != nil {
			return err
		}
		sysBucket = buildOverrideBucket(list)
	}
	if needTenant {
		list, err := m.store.ListOverrides(ctx, tenantID)
		if err != nil {
			return err
		}
		tenantBucket = buildOverrideBucket(list)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.invalidateGen != curGen {
		// Invalidate() occurred during our DB fetch; do not commit pre-invalidation data.
		return nil
	}
	if ver < m.overrideVer {
		// Never regress monotonic overrideVer with an older snapshot.
		return nil
	}
	if ver > m.overrideVer {
		if !needSys || (tenantID != "" && !needTenant) {
			return nil
		}
		m.overrides = make(map[string]map[string]map[string]map[string]string)
		m.tzCache = make(map[string]*time.Location)
		m.overrideVer = ver
	}
	if needSys {
		m.overrides[""] = sysBucket
	}
	if needTenant {
		m.overrides[tenantID] = tenantBucket
	}
	return nil
}

// Localize resolves key in resource using the locale bound on ctx (falling back
// through the BCP-47 fallback chain, DB tenant override -> DB system override
// -> VFS merged resource -> inherited base resources) and formats optional
// named arguments ("{name}" placeholders). If the key cannot be found anywhere,
// it returns key itself and found=false.
func (m *Manager) Localize(ctx context.Context, resource, key string, args ...map[string]any) (string, bool) {
	res, ok := m.resources[resource]
	if !ok || key == "" {
		return key, false
	}
	locale, hasLoc := LocaleFromContext(ctx)
	if !hasLoc || locale == "" {
		locale = res.DefaultLocale
	}
	var tenantID string
	if b, ok := scope.Current(ctx); ok {
		tenantID = b.Ref.TenantID
	}
	if m.store != nil && ctx != nil {
		_ = m.ensureOverrides(ctx, tenantID)
	}

	chain := FallbackChain(locale, res.DefaultLocale)
	if !slices.Contains(chain, m.defaultLocale) {
		chain = append(chain, m.defaultLocale)
	}

	val, found := m.lookupWithInheritance(tenantID, resource, key, chain, map[string]bool{})
	if !found {
		return key, false
	}
	if len(args) > 0 && len(args[0]) > 0 {
		keys := make([]string, 0, len(args[0]))
		for k := range args[0] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys)*2)
		for _, k := range keys {
			pairs = append(pairs, "{"+k+"}", fmt.Sprint(args[0][k]))
		}
		val = strings.NewReplacer(pairs...).Replace(val)
	}
	return val, true
}

// T is a concise helper returning the localized string (or key if missing).
func (m *Manager) T(ctx context.Context, resource, key string, args ...map[string]any) string {
	val, _ := m.Localize(ctx, resource, key, args...)
	return val
}

func (m *Manager) lookupWithInheritance(tenantID, resource, key string, chain []string, visited map[string]bool) (string, bool) {
	if visited[resource] {
		return "", false
	}
	visited[resource] = true

	m.mu.RLock()
	// 1. Tenant DB override (highest precedence)
	if tenantID != "" {
		for _, loc := range chain {
			if v, ok := m.overrides[tenantID][resource][loc][key]; ok {
				m.mu.RUnlock()
				return v, true
			}
		}
	}
	// 2. System DB override
	for _, loc := range chain {
		if v, ok := m.overrides[""][resource][loc][key]; ok {
			m.mu.RUnlock()
			return v, true
		}
	}
	m.mu.RUnlock()

	// 3. VFS merged static texts
	for _, loc := range chain {
		if v, ok := m.staticTexts[resource][loc][key]; ok {
			return v, true
		}
	}

	// 4. Inherited base resources
	for _, base := range m.resources[resource].BaseResources {
		if v, ok := m.lookupWithInheritance(tenantID, base, key, chain, visited); ok {
			return v, true
		}
	}
	return "", false
}

// ResolveTenantTimezone resolves the tenant's configured IANA timezone (caching
// by override version) and defaults to time.UTC when unset.
func (m *Manager) ResolveTenantTimezone(ctx context.Context, tenantID string) (*time.Location, error) {
	if tenantID == "" || m.store == nil {
		return time.UTC, nil
	}
	if err := m.ensureOverrides(ctx, tenantID); err != nil {
		return time.UTC, err
	}
	m.mu.RLock()
	loadedVer := m.overrideVer
	loadedGen := m.invalidateGen
	if loc, ok := m.tzCache[tenantID]; ok {
		m.mu.RUnlock()
		return loc, nil
	}
	m.mu.RUnlock()

	tzName, found, err := m.store.GetTenantTimezone(ctx, tenantID)
	if err != nil {
		return time.UTC, err
	}
	loc := time.UTC
	if found && strings.TrimSpace(tzName) != "" {
		parsed, err := ParseLocation(tzName)
		if err != nil {
			return time.UTC, err
		}
		loc = parsed
	}
	m.mu.Lock()
	if m.overrideVer == loadedVer && m.invalidateGen == loadedGen {
		m.tzCache[tenantID] = loc
	}
	m.mu.Unlock()
	return loc, nil
}

// Middleware negotiates locale from query parameter (?lang=), Accept-Language
// header, and resolves the tenant's IANA timezone into ctx.
func Middleware(manager *Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if manager == nil {
				next.ServeHTTP(w, r)
				return
			}
			ctx := r.Context()
			rawLang := r.URL.Query().Get("lang")
			if rawLang == "" {
				rawLang = r.Header.Get("Accept-Language")
			}
			locale := manager.Negotiate(rawLang)
			ctx = WithLocale(ctx, locale)
			w.Header().Set("Content-Language", locale)

			if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != "" {
				if loc, err := manager.ResolveTenantTimezone(ctx, b.Ref.TenantID); err == nil && loc != nil {
					ctx = WithTimezone(ctx, loc)
				}
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
