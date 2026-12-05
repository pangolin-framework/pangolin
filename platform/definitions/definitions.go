// Package definitions implements a multi-service Dynamic Definition Store
// partitioned by service_namespace so independent microservices sharing a
// platform database can publish Permission, Setting, Feature, and i18n
// definitions at startup without overwriting each other, while admin portals
// and API gateways merge all namespaces via CompositeDefinitionReader.
package definitions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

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
	Key         string          `json:"key"`
	Default     json.RawMessage `json:"default,omitempty"`
	Inherit     bool            `json:"inherit"`
	Group       string          `json:"group,omitempty"`
	DisplayName string          `json:"display_name,omitempty"`
	Description string          `json:"description,omitempty"`
	Encrypted   bool            `json:"encrypted,omitempty"`
}

// ProjectSetting converts a runtime settings.Definition to serializable metadata.
func ProjectSetting(d settings.Definition) SettingMetadata {
	return SettingMetadata{
		Key:         d.Key,
		Default:     append(json.RawMessage(nil), d.Default...),
		Inherit:     d.Inherit,
		Group:       d.Group,
		DisplayName: d.DisplayName,
		Description: d.Description,
		Encrypted:   d.Encrypted,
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
	now   func() time.Time
}

// NewPublisher creates a Publisher backed by store.
func NewPublisher(store Store, now func() time.Time) (*Publisher, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	if now == nil {
		now = time.Now
	}
	return &Publisher{store: store, now: now}, nil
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
		if name == "" {
			return fmt.Errorf("%w: empty %s definition name", ErrInvalid, kind)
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
		if err := add(KindPermission, perm.Code, perm); err != nil {
			return PublishResult{}, err
		}
	}
	for _, st := range bundle.Settings {
		if err := add(KindSetting, st.Key, st); err != nil {
			return PublishResult{}, err
		}
	}
	for _, ft := range bundle.Features {
		if err := add(KindFeature, ft.Name, ft); err != nil {
			return PublishResult{}, err
		}
	}
	for _, res := range bundle.I18n {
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
		out := *r.cached
		r.mu.RUnlock()
		return out, nil
	}
	r.mu.RUnlock()

	entries, err := r.store.ListAll(ctx)
	if err != nil {
		return CompositeCatalog{}, err
	}
	nsSet := map[string]struct{}{}
	cat := CompositeCatalog{Fingerprint: fp}
	for _, e := range entries {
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
	sort.Slice(cat.Permissions, func(i, j int) bool { return cat.Permissions[i].Code < cat.Permissions[j].Code })
	sort.Slice(cat.Settings, func(i, j int) bool { return cat.Settings[i].Key < cat.Settings[j].Key })
	sort.Slice(cat.Features, func(i, j int) bool { return cat.Features[i].Name < cat.Features[j].Name })
	sort.Slice(cat.I18n, func(i, j int) bool { return cat.I18n[i].Name < cat.I18n[j].Name })

	r.mu.Lock()
	r.fingerprint = fp
	cp := cat
	r.cached = &cp
	r.mu.Unlock()
	return cat, nil
}
