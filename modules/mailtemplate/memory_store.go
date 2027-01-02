package mailtemplate

import (
	"context"
	"sort"
	"sync"

	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// MemoryStore is a thread-safe, scope-isolated in-memory OverrideStore for tests.
type MemoryStore struct {
	mu      sync.RWMutex
	records map[string]OverrideRecord
}

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{records: make(map[string]OverrideRecord)}
}

func keyFor(b scope.ScopeBinding, kind OverrideKind, name, locale string) string {
	return b.Ref.TenantID + "\x00" + b.Ref.Kind + "\x00" + b.Ref.ID + "\x00" + string(kind) + "\x00" + name + "\x00" + i18n.NormalizeLocale(locale)
}

func (m *MemoryStore) Get(ctx context.Context, kind OverrideKind, name, locale string) (OverrideRecord, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return OverrideRecord{}, false, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, found := m.records[keyFor(b, kind, name, locale)]
	return rec, found, nil
}

func (m *MemoryStore) Upsert(ctx context.Context, rec OverrideRecord, expectedVersion int64) (OverrideRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return OverrideRecord{}, scope.ErrDenied
	}
	rec.TenantID = b.Ref.TenantID
	rec.ScopeKind = b.Ref.Kind
	rec.ScopeID = b.Ref.ID
	rec.Locale = i18n.NormalizeLocale(rec.Locale)
	k := keyFor(b, rec.Kind, rec.Name, rec.Locale)
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, exists := m.records[k]
	if expectedVersion > 0 && (!exists || existing.Version != expectedVersion) {
		return OverrideRecord{}, ErrConflict
	}
	if exists {
		rec.CreatedAt = existing.CreatedAt
		rec.Version = existing.Version + 1
	} else {
		rec.Version = 1
	}
	m.records[k] = rec
	return rec, nil
}

func (m *MemoryStore) Delete(ctx context.Context, kind OverrideKind, name, locale string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	k := keyFor(b, kind, name, locale)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.records[k]; !exists {
		return ErrNotFound
	}
	delete(m.records, k)
	return nil
}

func (m *MemoryStore) ListForName(ctx context.Context, kind OverrideKind, name string) ([]OverrideRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []OverrideRecord
	for _, rec := range m.records {
		if rec.TenantID == b.Ref.TenantID && rec.ScopeKind == b.Ref.Kind && rec.ScopeID == b.Ref.ID &&
			rec.Kind == kind && rec.Name == name {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Locale < out[j].Locale })
	return out, nil
}
