package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// DecisionLogRecord stores one redacted decision evaluation audit record.
type DecisionLogRecord struct {
	DecisionID       string           `json:"decision_id"`
	ParentDecisionID string           `json:"parent_decision_id,omitempty"`
	TenantID         string           `json:"tenant_id"`
	ScopeKind        string           `json:"scope_kind"`
	ScopeID          string           `json:"scope_id"`
	DecisionName     string           `json:"decision_name"`
	Provider         string           `json:"provider"`
	ModelVersion     string           `json:"model_version,omitempty"`
	ResolutionSource ResolutionSource `json:"resolution_source,omitempty"`
	Determined       bool             `json:"determined"`
	Confidence       *float64         `json:"confidence,omitempty"`
	UndeterminedCode UndeterminedCode `json:"undetermined_code,omitempty"`
	UndeterminedMsg  string           `json:"undetermined_message,omitempty"`
	InputRedacted    json.RawMessage  `json:"input_redacted,omitempty"`
	OutputRedacted   json.RawMessage  `json:"output_redacted,omitempty"`
	DurationMS       int64            `json:"duration_ms"`
	CreatedAt        time.Time        `json:"created_at"`
}

// LogFilter filters decision log records inside the caller's scope.
type LogFilter struct {
	DecisionName   string
	DeterminedOnly *bool
	Limit          int
	Offset         int
}

// LogStore persists redacted DecisionLogRecords isolated by tenant and scope.
type LogStore interface {
	InsertLog(ctx context.Context, rec DecisionLogRecord) error
	GetLog(ctx context.Context, decisionID string) (DecisionLogRecord, bool, error)
	ListLogs(ctx context.Context, filter LogFilter) ([]DecisionLogRecord, error)
}

// MemoryLogStore is a concurrency-safe in-memory LogStore.
type MemoryLogStore struct {
	mu      sync.RWMutex
	records []DecisionLogRecord
	byID    map[string]int
}

func NewMemoryLogStore() *MemoryLogStore {
	return &MemoryLogStore{byID: map[string]int{}}
}

func (m *MemoryLogStore) InsertLog(ctx context.Context, rec DecisionLogRecord) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if rec.DecisionID == "" || rec.DecisionName == "" {
		return ErrInvalid
	}
	rec.TenantID = b.Ref.TenantID
	rec.ScopeKind = b.Ref.Kind
	rec.ScopeID = b.Ref.ID
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.byID[rec.DecisionID]; dup {
		return ErrConflict
	}
	m.byID[rec.DecisionID] = len(m.records)
	m.records = append(m.records, rec)
	return nil
}

func (m *MemoryLogStore) GetLog(ctx context.Context, decisionID string) (DecisionLogRecord, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return DecisionLogRecord{}, false, scope.ErrDenied
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	idx, exists := m.byID[decisionID]
	if !exists {
		return DecisionLogRecord{}, false, nil
	}
	rec := m.records[idx]
	if rec.TenantID != b.Ref.TenantID || rec.ScopeKind != b.Ref.Kind || rec.ScopeID != b.Ref.ID {
		return DecisionLogRecord{}, false, nil
	}
	return cloneLogRecord(rec), true, nil
}

func (m *MemoryLogStore) ListLogs(ctx context.Context, filter LogFilter) ([]DecisionLogRecord, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matched []DecisionLogRecord
	for i := len(m.records) - 1; i >= 0; i-- {
		r := m.records[i]
		if r.TenantID != b.Ref.TenantID || r.ScopeKind != b.Ref.Kind || r.ScopeID != b.Ref.ID {
			continue
		}
		if filter.DecisionName != "" && r.DecisionName != filter.DecisionName {
			continue
		}
		if filter.DeterminedOnly != nil && r.Determined != *filter.DeterminedOnly {
			continue
		}
		matched = append(matched, cloneLogRecord(r))
	}
	if offset >= len(matched) {
		return nil, nil
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[offset:end], nil
}

func cloneLogRecord(r DecisionLogRecord) DecisionLogRecord {
	if r.Confidence != nil {
		v := *r.Confidence
		r.Confidence = &v
	}
	r.InputRedacted = slices.Clone(r.InputRedacted)
	r.OutputRedacted = slices.Clone(r.OutputRedacted)
	return r
}

var _ LogStore = (*MemoryLogStore)(nil)

type logTask struct {
	ctx context.Context
	rec DecisionLogRecord
}

// AsyncLogWriter writes DecisionLogRecords from a bounded non-blocking queue
// using detached short writable UOWs.
type AsyncLogWriter struct {
	store  LogStore
	uowMgr uow.UnitOfWorkManager
	ch     chan logTask
	onErr  func(error)

	mu      sync.Mutex
	started bool
	closed  bool
	done    chan struct{}
}

func NewAsyncLogWriter(store LogStore, uowMgr uow.UnitOfWorkManager, bufferSize int, onErr func(error)) *AsyncLogWriter {
	if bufferSize <= 0 {
		bufferSize = 256
	}
	return &AsyncLogWriter{
		store:  store,
		uowMgr: uowMgr,
		ch:     make(chan logTask, bufferSize),
		onErr:  onErr,
		done:   make(chan struct{}),
	}
}

func (w *AsyncLogWriter) Start() {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.mu.Unlock()
	go func() {
		defer close(w.done)
		for task := range w.ch {
			if err := writeLogDetached(task.ctx, w.store, w.uowMgr, task.rec); err != nil {
				if w.onErr != nil {
					w.onErr(err)
				} else {
					slog.WarnContext(task.ctx, "async decision log write failed", "decision_id", task.rec.DecisionID, "error", err)
				}
			}
		}
	}()
}

func (w *AsyncLogWriter) Enqueue(ctx context.Context, rec DecisionLogRecord) bool {
	w.mu.Lock()
	closed := w.closed
	if closed {
		w.mu.Unlock()
		return false
	}
	select {
	case w.ch <- logTask{ctx: uow.Detach(context.WithoutCancel(ctx)), rec: rec}:
		w.mu.Unlock()
		return true
	default:
		w.mu.Unlock()
		err := errors.New("DECISIONS_LOG_QUEUE_FULL")
		if w.onErr != nil {
			w.onErr(err)
		} else {
			slog.WarnContext(ctx, "decision log queue full; dropping record", "decision_id", rec.DecisionID)
		}
		return false
	}
}

func (w *AsyncLogWriter) Close(ctx context.Context) error {
	w.mu.Lock()
	if !w.started {
		w.closed = true
		w.mu.Unlock()
		return nil
	}
	if !w.closed {
		w.closed = true
		close(w.ch)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func writeLogDetached(ctx context.Context, store LogStore, uowMgr uow.UnitOfWorkManager, rec DecisionLogRecord) error {
	if store == nil {
		return nil
	}
	detached := uow.Detach(context.WithoutCancel(ctx))
	if uowMgr == nil {
		return store.InsertLog(detached, rec)
	}
	return uowMgr.Within(detached, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.InsertLog(txCtx, rec)
	})
}

func shouldLog(policy LogPolicy, determined bool) bool {
	switch policy {
	case LogNone:
		return false
	case LogUndeterminedOnly:
		return !determined
	default:
		return true
	}
}
