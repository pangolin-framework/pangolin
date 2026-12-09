// Package definitions implements a multi-service Dynamic Definition Store
// partitioned by service_namespace so independent microservices sharing a
// platform database can publish Permission, Setting, Feature, and i18n
// definitions at startup without overwriting each other, while admin portals
// and API gateways merge all namespaces via CompositeDefinitionReader.
package definitions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
)

var (
	ErrInvalid = errors.New("DEFINITIONS_INVALID")
	validNS    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

// Kind identifies the category of a dynamic definition entry.
type Kind string

const (
	KindPermission Kind = "permission"
	KindSetting    Kind = "setting"
	KindFeature    Kind = "feature"
	KindI18n       Kind = "i18n"
)

// Entry is one persisted definition snapshot owned by ServiceNamespace.
type Entry struct {
	ServiceNamespace string    `json:"service_namespace"`
	Kind             Kind      `json:"kind"`
	Name             string    `json:"name"`
	ContentHash      string    `json:"content_hash"`
	PayloadJSON      string    `json:"payload_json"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// SettingMetadata is the JSON-serializable projection of settings.Definition.
type SettingMetadata struct {
	Key               string          `json:"key"`
	Default           json.RawMessage `json:"default,omitempty"`
	Inherit           bool            `json:"inherit"`
	DisallowUserLayer bool            `json:"disallow_user_layer,omitempty"`
	Group             string          `json:"group,omitempty"`
	DisplayName       string          `json:"display_name,omitempty"`
	Description       string          `json:"description,omitempty"`
	Encrypted         bool            `json:"encrypted,omitempty"`
}

// ProjectSetting converts a runtime settings.Definition to serializable metadata.
func ProjectSetting(d settings.Definition) SettingMetadata {
	return SettingMetadata{
		Key:               d.Key,
		Default:           append(json.RawMessage(nil), d.Default...),
		Inherit:           d.Inherit,
		DisallowUserLayer: d.DisallowUserLayer,
		Group:             d.Group,
		DisplayName:       d.DisplayName,
		Description:       d.Description,
		Encrypted:         d.Encrypted,
	}
}

// Bundle collects one microservice's startup definitions.
type Bundle struct {
	Permissions []policy.PermissionDefinition
	Settings    []SettingMetadata
	Features    []features.FeatureDefinition
	I18n        []i18n.Resource
}

// PublishResult reports what PublishNamespace wrote or skipped.
type PublishResult struct {
	Skipped  bool
	Upserted int
	Deleted  int
	Hash     string
}

// CompositeCatalog is the merged cross-service definition view returned by CompositeDefinitionReader.
type CompositeCatalog struct {
	Fingerprint string                        `json:"fingerprint"`
	Namespaces  []string                      `json:"namespaces"`
	Permissions []policy.PermissionDefinition `json:"permissions"`
	Settings    []SettingMetadata             `json:"settings"`
	Features    []features.FeatureDefinition  `json:"features"`
	I18n        []i18n.Resource               `json:"i18n"`
}

// Store is the persistence contract implemented by platform/definitions/database.
type Store interface {
	ListNamespace(ctx context.Context, serviceNamespace string) ([]Entry, error)
	ListAll(ctx context.Context) ([]Entry, error)
	ApplyNamespaceChanges(ctx context.Context, serviceNamespace string, upserts []Entry, deleteKeys []EntryKey) error
	Fingerprint(ctx context.Context) (string, error)
}

// EntryKey identifies one entry inside a service namespace.
type EntryKey struct {
	Kind Kind
	Name string
}

// Publisher synchronizes one service's Bundle into its own service_namespace.
type Publisher struct {
	store Store
	clock clock.Clock
}

func (p *Publisher) now() time.Time { return clock.Effective(p.clock).Now().UTC() }

// NewPublisher creates a Publisher backed by store using clk (nil defaults to clock.System()).
func NewPublisher(store Store, clk clock.Clock) (*Publisher, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	return &Publisher{store: store, clock: clock.Effective(clk)}, nil
}

func entryHash(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func bundleDigest(entries []Entry) string {
	h := sha256.New()
	for _, e := range entries {
		h.Write([]byte(string(e.Kind) + "\x00" + e.Name + "\x00" + e.ContentHash + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// PublishNamespace hashes and compares bundle against existing rows in
// serviceNamespace. If the combined namespace digest matches, zero writes are
// executed. Otherwise only changed entries are upserted and only stale entries
// belonging to serviceNamespace are removed (other namespaces are untouched).
func (p *Publisher) PublishNamespace(ctx context.Context, serviceNamespace string, bundle Bundle) (PublishResult, error) {
	if p == nil || ctx == nil {
		return PublishResult{}, ErrInvalid
	}
	ns := strings.TrimSpace(serviceNamespace)
	if !validNS.MatchString(ns) {
		return PublishResult{}, fmt.Errorf("%w: invalid service_namespace %q", ErrInvalid, serviceNamespace)
	}
	now := p.now().UTC()
	desired := make([]Entry, 0, len(bundle.Permissions)+len(bundle.Settings)+len(bundle.Features)+len(bundle.I18n))
	seen := map[EntryKey]bool{}

	add := func(kind Kind, name string, payload any) error {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 191 || strings.ContainsAny(name, "\x00\n\r") {
			return fmt.Errorf("%w: invalid %s definition name %q", ErrInvalid, kind, name)
		}
		k := EntryKey{Kind: kind, Name: name}
		if seen[k] {
			return fmt.Errorf("%w: duplicate %s definition %q", ErrInvalid, kind, name)
		}
		seen[k] = true
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		s := string(raw)
		desired = append(desired, Entry{
			ServiceNamespace: ns,
			Kind:             kind,
			Name:             name,
			ContentHash:      entryHash(s),
			PayloadJSON:      s,
			UpdatedAt:        now,
		})
		return nil
	}

	for _, perm := range bundle.Permissions {
		perm.Code = strings.TrimSpace(perm.Code)
		if len(perm.AllowedScopeKinds) > 0 {
			kinds := make([]string, len(perm.AllowedScopeKinds))
			copy(kinds, perm.AllowedScopeKinds)
			sort.Strings(kinds)
			perm.AllowedScopeKinds = kinds
		}
		if err := add(KindPermission, perm.Code, perm); err != nil {
			return PublishResult{}, err
		}
	}
	for _, st := range bundle.Settings {
		st.Key = strings.TrimSpace(st.Key)
		if len(bytes.TrimSpace(st.Default)) > 0 {
			canon, err := canonicalizeJSON(st.Default)
			if err != nil {
				return PublishResult{}, fmt.Errorf("%w: invalid setting %q default JSON: %v", ErrInvalid, st.Key, err)
			}
			st.Default = canon
		} else {
			st.Default = nil
		}
		if err := add(KindSetting, st.Key, st); err != nil {
			return PublishResult{}, err
		}
	}
	for _, ft := range bundle.Features {
		ft.Name = strings.TrimSpace(ft.Name)
		if err := add(KindFeature, ft.Name, ft); err != nil {
			return PublishResult{}, err
		}
	}
	for _, res := range bundle.I18n {
		res.Name = strings.TrimSpace(res.Name)
		if err := add(KindI18n, res.Name, res); err != nil {
			return PublishResult{}, err
		}
	}

	sort.Slice(desired, func(i, j int) bool {
		if desired[i].Kind != desired[j].Kind {
			return desired[i].Kind < desired[j].Kind
		}
		return desired[i].Name < desired[j].Name
	})
	desiredDigest := bundleDigest(desired)

	existing, err := p.store.ListNamespace(ctx, ns)
	if err != nil {
		return PublishResult{}, err
	}
	if len(desired) > 0 {
		all, err := p.store.ListAll(ctx)
		if err != nil {
			return PublishResult{}, err
		}
		for _, e := range all {
			if e.ServiceNamespace != ns && seen[EntryKey{Kind: e.Kind, Name: e.Name}] {
				return PublishResult{}, fmt.Errorf(
					"%w: %s definition %q already owned by service_namespace %q",
					ErrInvalid, e.Kind, e.Name, e.ServiceNamespace,
				)
			}
		}
	}
	sort.Slice(existing, func(i, j int) bool {
		if existing[i].Kind != existing[j].Kind {
			return existing[i].Kind < existing[j].Kind
		}
		return existing[i].Name < existing[j].Name
	})
	if bundleDigest(existing) == desiredDigest {
		return PublishResult{Skipped: true, Hash: desiredDigest}, nil
	}

	existingMap := make(map[EntryKey]string, len(existing))
	for _, e := range existing {
		existingMap[EntryKey{Kind: e.Kind, Name: e.Name}] = e.ContentHash
	}

	var upserts []Entry
	for _, d := range desired {
		k := EntryKey{Kind: d.Kind, Name: d.Name}
		if prevHash, ok := existingMap[k]; !ok || prevHash != d.ContentHash {
			upserts = append(upserts, d)
		}
	}
	var deletes []EntryKey
	for _, e := range existing {
		k := EntryKey{Kind: e.Kind, Name: e.Name}
		if !seen[k] {
			deletes = append(deletes, k)
		}
	}

	if err := p.store.ApplyNamespaceChanges(ctx, ns, upserts, deletes); err != nil {
		return PublishResult{}, err
	}
	return PublishResult{
		Skipped:  false,
		Upserted: len(upserts),
		Deleted:  len(deletes),
		Hash:     desiredDigest,
	}, nil
}

// CompositeDefinitionReader merges definitions across all service namespaces
// with fingerprint-based automatic cache invalidation.
type CompositeDefinitionReader struct {
	store Store

	mu          sync.RWMutex
	fingerprint string
	cached      *CompositeCatalog
}

// NewCompositeReader creates a version-aware cached CompositeDefinitionReader.
func NewCompositeReader(store Store) (*CompositeDefinitionReader, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	return &CompositeDefinitionReader{store: store}, nil
}

func canonicalizeJSON(raw json.RawMessage) (json.RawMessage, error) {
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	canon, err := json.Marshal(decoded)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(canon), nil
}

func entriesFingerprint(entries []Entry) string {
	sorted := make([]Entry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ServiceNamespace != sorted[j].ServiceNamespace {
			return sorted[i].ServiceNamespace < sorted[j].ServiceNamespace
		}
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		return sorted[i].Name < sorted[j].Name
	})
	h := sha256.New()
	for _, e := range sorted {
		h.Write([]byte(e.ServiceNamespace + "\x00" + string(e.Kind) + "\x00" + e.Name + "\x00" + e.ContentHash + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	cp := make([]string, len(src))
	copy(cp, src)
	return cp
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneCatalog(c CompositeCatalog) CompositeCatalog {
	out := CompositeCatalog{
		Fingerprint: c.Fingerprint,
		Namespaces:  cloneStrings(c.Namespaces),
	}
	if c.Permissions != nil {
		out.Permissions = make([]policy.PermissionDefinition, len(c.Permissions))
		for i, p := range c.Permissions {
			p.AllowedScopeKinds = cloneStrings(p.AllowedScopeKinds)
			out.Permissions[i] = p
		}
	}
	if c.Settings != nil {
		out.Settings = make([]SettingMetadata, len(c.Settings))
		for i, s := range c.Settings {
			if s.Default != nil {
				s.Default = append(json.RawMessage(nil), s.Default...)
			}
			out.Settings[i] = s
		}
	}
	if c.Features != nil {
		out.Features = make([]features.FeatureDefinition, len(c.Features))
		for i, f := range c.Features {
			f.Min = cloneInt64Ptr(f.Min)
			f.Max = cloneInt64Ptr(f.Max)
			f.Options = cloneStrings(f.Options)
			out.Features[i] = f
		}
	}
	if c.I18n != nil {
		out.I18n = make([]i18n.Resource, len(c.I18n))
		for i, r := range c.I18n {
			r.BaseResources = cloneStrings(r.BaseResources)
			out.I18n[i] = r
		}
	}
	return out
}

// Read returns the merged CompositeCatalog across all service namespaces,
// automatically refreshing when the underlying store fingerprint changes.
func (r *CompositeDefinitionReader) Read(ctx context.Context) (CompositeCatalog, error) {
	if r == nil || ctx == nil {
		return CompositeCatalog{}, ErrInvalid
	}
	fp, err := r.store.Fingerprint(ctx)
	if err != nil {
		return CompositeCatalog{}, err
	}
	r.mu.RLock()
	if r.cached != nil && r.fingerprint == fp {
		out := cloneCatalog(*r.cached)
		r.mu.RUnlock()
		return out, nil
	}
	r.mu.RUnlock()

	entries, err := r.store.ListAll(ctx)
	if err != nil {
		return CompositeCatalog{}, err
	}
	actualFP := entriesFingerprint(entries)
	ordered := make([]Entry, len(entries))
	copy(ordered, entries)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Kind != ordered[j].Kind {
			return ordered[i].Kind < ordered[j].Kind
		}
		if ordered[i].Name != ordered[j].Name {
			return ordered[i].Name < ordered[j].Name
		}
		return ordered[i].ServiceNamespace < ordered[j].ServiceNamespace
	})

	nsSet := map[string]struct{}{}
	ownerByKey := make(map[EntryKey]string, len(ordered))
	cat := CompositeCatalog{Fingerprint: actualFP}
	for _, e := range ordered {
		k := EntryKey{Kind: e.Kind, Name: e.Name}
		if prevNS, exists := ownerByKey[k]; exists && prevNS != e.ServiceNamespace {
			return CompositeCatalog{}, fmt.Errorf(
				"%w: cross-service conflict on %s definition %q between %q and %q",
				ErrInvalid, e.Kind, e.Name, prevNS, e.ServiceNamespace,
			)
		}
		ownerByKey[k] = e.ServiceNamespace
		nsSet[e.ServiceNamespace] = struct{}{}
		switch e.Kind {
		case KindPermission:
			var p policy.PermissionDefinition
			if err := json.Unmarshal([]byte(e.PayloadJSON), &p); err != nil {
				return CompositeCatalog{}, err
			}
			cat.Permissions = append(cat.Permissions, p)
		case KindSetting:
			var s SettingMetadata
			if err := json.Unmarshal([]byte(e.PayloadJSON), &s); err != nil {
				return CompositeCatalog{}, err
			}
			cat.Settings = append(cat.Settings, s)
		case KindFeature:
			var f features.FeatureDefinition
			if err := json.Unmarshal([]byte(e.PayloadJSON), &f); err != nil {
				return CompositeCatalog{}, err
			}
			cat.Features = append(cat.Features, f)
		case KindI18n:
			var res i18n.Resource
			if err := json.Unmarshal([]byte(e.PayloadJSON), &res); err != nil {
				return CompositeCatalog{}, err
			}
			cat.I18n = append(cat.I18n, res)
		}
	}
	for ns := range nsSet {
		cat.Namespaces = append(cat.Namespaces, ns)
	}
	sort.Strings(cat.Namespaces)
	sort.SliceStable(cat.Permissions, func(i, j int) bool { return cat.Permissions[i].Code < cat.Permissions[j].Code })
	sort.SliceStable(cat.Settings, func(i, j int) bool { return cat.Settings[i].Key < cat.Settings[j].Key })
	sort.SliceStable(cat.Features, func(i, j int) bool { return cat.Features[i].Name < cat.Features[j].Name })
	sort.SliceStable(cat.I18n, func(i, j int) bool { return cat.I18n[i].Name < cat.I18n[j].Name })

	r.mu.Lock()
	r.fingerprint = actualFP
	cp := cloneCatalog(cat)
	r.cached = &cp
	r.mu.Unlock()
	return cat, nil
}
