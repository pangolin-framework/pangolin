package mail

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// MemoryStore is a thread-safe, scope-isolated in-memory DeliveryStore for tests.
type MemoryStore struct {
	mu      sync.RWMutex
	records map[string]DeliveryRecord
	idem    map[string]string
}

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		records: make(map[string]DeliveryRecord),
		idem:    make(map[string]string),
	}
}

func scopePrefix(b scope.ScopeBinding) string {
	return b.Ref.TenantID + "\x00" + b.Ref.Kind + "\x00" + b.Ref.ID
}

func cloneRecord(r DeliveryRecord) DeliveryRecord {
	r.Recipients = slices.Clone(r.Recipients)
	if r.SentAt != nil {
		ts := *r.SentAt
		r.SentAt = &ts
	}
	return r
}

func (m *MemoryStore) Create(ctx context.Context, rec DeliveryRecord) (DeliveryRecord, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return DeliveryRecord{}, false, scope.ErrDenied
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.TenantID = b.Ref.TenantID
	rec.ScopeKind = b.Ref.Kind
	rec.ScopeID = b.Ref.ID
	if rec.Version <= 0 {
		rec.Version = 1
	}
	if rec.IdempotencyKey != "" {
		ik := scopePrefix(b) + "\x00" + rec.IdempotencyKey
		if existingID, dup := m.idem[ik]; dup {
			return cloneRecord(m.records[existingID]), false, nil
		}
		m.idem[ik] = rec.ID
	}
	m.records[rec.ID] = cloneRecord(rec)
	return cloneRecord(rec), true, nil
}

func (m *MemoryStore) GetByID(ctx context.Context, id string) (DeliveryRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return DeliveryRecord{}, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, found := m.records[id]
	if !found || rec.TenantID != b.Ref.TenantID || rec.ScopeKind != b.Ref.Kind || rec.ScopeID != b.Ref.ID {
		return DeliveryRecord{}, ErrNotFound
	}
	return cloneRecord(rec), nil
}

func (m *MemoryStore) GetByIdempotencyKey(ctx context.Context, key string) (DeliveryRecord, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return DeliveryRecord{}, false, scope.ErrDenied
	}
	if strings.TrimSpace(key) == "" {
		return DeliveryRecord{}, false, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, found := m.idem[scopePrefix(b)+"\x00"+strings.TrimSpace(key)]
	if !found {
		return DeliveryRecord{}, false, nil
	}
	return cloneRecord(m.records[id]), true, nil
}

func (m *MemoryStore) UpdateState(ctx context.Context, id string, expectedVersion int64, status DeliveryStatus, attempts int, lastError string, sentAt *time.Time) (DeliveryRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return DeliveryRecord{}, scope.ErrDenied
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, found := m.records[id]
	if !found || rec.TenantID != b.Ref.TenantID || rec.ScopeKind != b.Ref.Kind || rec.ScopeID != b.Ref.ID {
		return DeliveryRecord{}, ErrNotFound
	}
	if expectedVersion > 0 && rec.Version != expectedVersion {
		return DeliveryRecord{}, ErrConflict
	}
	rec.Status = status
	rec.AttemptCount = attempts
	rec.LastError = lastError
	if sentAt != nil {
		ts := *sentAt
		rec.SentAt = &ts
	}
	rec.Version++
	m.records[id] = cloneRecord(rec)
	return cloneRecord(rec), nil
}

func (m *MemoryStore) List(ctx context.Context, req ListDeliveriesRequest) (paging.PageResult[DeliveryRecord], error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return paging.PageResult[DeliveryRecord]{}, scope.ErrDenied
	}
	norm, err := (paging.Config{
		AllowedSorts: []string{"created_at", "id"},
		DefaultSorts: []paging.SortField{{Field: "created_at", Desc: true}, {Field: "id", Desc: true}},
	}).Normalize(req.Page)
	if err != nil {
		return paging.PageResult[DeliveryRecord]{}, err
	}
	m.mu.RLock()
	var items []DeliveryRecord
	for _, rec := range m.records {
		if rec.TenantID != b.Ref.TenantID || rec.ScopeKind != b.Ref.Kind || rec.ScopeID != b.Ref.ID {
			continue
		}
		if req.Status != "" && rec.Status != req.Status {
			continue
		}
		items = append(items, cloneRecord(rec))
	}
	m.mu.RUnlock()

	sort.Slice(items, func(i, j int) bool {
		for _, sf := range norm.Sorts {
			switch sf.Field {
			case "created_at":
				if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
					if sf.Desc {
						return items[i].CreatedAt.After(items[j].CreatedAt)
					}
					return items[i].CreatedAt.Before(items[j].CreatedAt)
				}
			case "id":
				if items[i].ID != items[j].ID {
					if sf.Desc {
						return items[i].ID > items[j].ID
					}
					return items[i].ID < items[j].ID
				}
			}
		}
		return items[i].ID > items[j].ID
	})

	total := int64(len(items))
	start := norm.Offset
	if norm.UsingCursor() {
		found := false
		for i, it := range items {
			if it.ID == norm.Cursor {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return paging.PageResult[DeliveryRecord]{}, fmt.Errorf("%w: unknown cursor", paging.ErrCursorInvalid)
		}
	}
	if start >= len(items) {
		return paging.PageResult[DeliveryRecord]{Items: []DeliveryRecord{}, Total: total, Limit: norm.Limit, Offset: start}, nil
	}
	end := min(start+norm.Limit, len(items))
	page := items[start:end]
	hasMore := end < len(items)
	nextCursor := ""
	if hasMore {
		nextCursor = page[len(page)-1].ID
	}
	return paging.PageResult[DeliveryRecord]{
		Items:      page,
		Total:      total,
		Limit:      norm.Limit,
		Offset:     start,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}
