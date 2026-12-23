package aiagent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// MemoryStore groups concurrency-safe in-memory implementations of
// ConversationStore, RunStore, and ProviderContextStore for tests and
// non-durable single-node runs.
type MemoryStore struct {
	mu            sync.Mutex
	conversations map[string]ConversationRecord
	runs          map[string]RunRecord
	contexts      map[string]ProviderContextSnapshot
}

// NewMemoryStore creates an empty in-memory three-layer agent store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		conversations: map[string]ConversationRecord{},
		runs:          map[string]RunRecord{},
		contexts:      map[string]ProviderContextSnapshot{},
	}
}

// Durable reports false for in-memory reference stores.
func (*MemoryStore) Durable() bool { return false }

// ConversationStore returns the ConversationStore view.
func (m *MemoryStore) ConversationStore() ConversationStore { return memConvStore{m} }

// RunStore returns the RunStore view.
func (m *MemoryStore) RunStore() RunStore { return memRunStore{m} }

// ContextStore returns the ProviderContextStore view.
func (m *MemoryStore) ContextStore() ProviderContextStore { return memCtxStore{m} }

type memConvStore struct{ m *MemoryStore }
type memRunStore struct{ m *MemoryStore }
type memCtxStore struct{ m *MemoryStore }

func (memConvStore) Durable() bool { return false }
func (memRunStore) Durable() bool  { return false }

func convMapKey(k ConversationKey) string {
	return k.Owner.TenantID + "|" + k.Owner.Kind + "|" + k.Owner.ID + "|" + k.Principal.Kind + "|" + k.Principal.ID + "|" + k.WorkspaceID + "|" + k.ConversationID
}

func ctxMapKey(k ProviderContextKey) string {
	return k.Owner.TenantID + "|" + k.Owner.Kind + "|" + k.Owner.ID + "|" + k.Principal.Kind + "|" + k.Principal.ID + "|" + k.WorkspaceID + "|" + k.ConversationID
}

func runMapKey(owner scope.ScopeRef, runID string) string {
	return owner.TenantID + "|" + owner.Kind + "|" + owner.ID + "|" + runID
}

func (s memConvStore) GetOrCreate(_ context.Context, key ConversationKey, now time.Time) (ConversationRecord, error) {
	if !key.Valid() {
		return ConversationRecord{}, ErrInvalid
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	mk := convMapKey(key)
	if rec, ok := s.m.conversations[mk]; ok {
		return cloneConversation(rec), nil
	}
	rec := ConversationRecord{
		Key:       key,
		Revision:  1,
		CreatedAt: now.UTC(),
		UpdatedAt: now.UTC(),
	}
	s.m.conversations[mk] = cloneConversation(rec)
	return cloneConversation(rec), nil
}

func (s memConvStore) AppendMessagesCAS(_ context.Context, key ConversationKey, expectedRevision int64, messages []ai.Message, updatedAt time.Time) (ConversationRecord, error) {
	if !key.Valid() || expectedRevision <= 0 {
		return ConversationRecord{}, ErrInvalid
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	mk := convMapKey(key)
	rec, ok := s.m.conversations[mk]
	if !ok {
		return ConversationRecord{}, ErrNotFound
	}
	if rec.Revision != expectedRevision {
		return ConversationRecord{}, ErrConflict
	}
	rec.Messages = append(rec.Messages, cloneMessages(messages)...)
	rec.Revision++
	rec.UpdatedAt = updatedAt.UTC()
	s.m.conversations[mk] = cloneConversation(rec)
	return cloneConversation(rec), nil
}

func (s memRunStore) Create(_ context.Context, rec RunRecord) (RunRecord, error) {
	if rec.RunID == "" || rec.ConversationID == "" || scope.Validate(rec.Owner) != nil || rec.Principal.ID == "" {
		return RunRecord{}, ErrInvalid
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	mk := runMapKey(rec.Owner, rec.RunID)
	if _, dup := s.m.runs[mk]; dup {
		return RunRecord{}, ErrConflict
	}
	if rec.Revision <= 0 {
		rec.Revision = 1
	}
	s.m.runs[mk] = cloneRun(rec)
	return cloneRun(rec), nil
}

func (s memRunStore) Get(_ context.Context, owner scope.ScopeRef, runID string) (RunRecord, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	rec, ok := s.m.runs[runMapKey(owner, runID)]
	if !ok {
		return RunRecord{}, ErrNotFound
	}
	return cloneRun(rec), nil
}

func (s memRunStore) SaveCAS(_ context.Context, owner scope.ScopeRef, runID string, expectedRevision int64, rec RunRecord) (RunRecord, error) {
	if expectedRevision <= 0 || runID == "" || scope.Validate(owner) != nil {
		return RunRecord{}, ErrInvalid
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	mk := runMapKey(owner, runID)
	cur, ok := s.m.runs[mk]
	if !ok {
		return RunRecord{}, ErrNotFound
	}
	if cur.Revision != expectedRevision {
		return RunRecord{}, ErrConflict
	}
	rec.Revision = cur.Revision + 1
	s.m.runs[mk] = cloneRun(rec)
	return cloneRun(rec), nil
}

func (s memCtxStore) Get(_ context.Context, key ProviderContextKey) (ProviderContextSnapshot, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	snap, ok := s.m.contexts[ctxMapKey(key)]
	if !ok {
		return ProviderContextSnapshot{}, ErrNotFound
	}
	return cloneSnapshot(snap), nil
}

func (s memCtxStore) SaveCAS(_ context.Context, key ProviderContextKey, expectedRevision int64, snap ProviderContextSnapshot) (ProviderContextSnapshot, error) {
	if scope.Validate(key.Owner) != nil || key.ConversationID == "" {
		return ProviderContextSnapshot{}, ErrInvalid
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	mk := ctxMapKey(key)
	cur, exists := s.m.contexts[mk]
	if expectedRevision == 0 {
		if exists {
			return ProviderContextSnapshot{}, ErrConflict
		}
		snap.Key = key
		snap.Revision = 1
		if snap.ContextRevision <= 0 {
			snap.ContextRevision = 1
		}
		s.m.contexts[mk] = cloneSnapshot(snap)
		return cloneSnapshot(snap), nil
	}
	if !exists {
		return ProviderContextSnapshot{}, ErrNotFound
	}
	if cur.Revision != expectedRevision {
		return ProviderContextSnapshot{}, ErrConflict
	}
	snap.Key = key
	snap.Revision = cur.Revision + 1
	snap.ContextRevision = cur.ContextRevision + 1
	s.m.contexts[mk] = cloneSnapshot(snap)
	return cloneSnapshot(snap), nil
}

func (s memCtxStore) Invalidate(_ context.Context, key ProviderContextKey, _ time.Time) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	delete(s.m.contexts, ctxMapKey(key))
	return nil
}

func cloneMessages(in []ai.Message) []ai.Message {
	if len(in) == 0 {
		return nil
	}
	out := make([]ai.Message, len(in))
	for i, msg := range in {
		cp := msg
		cp.Parts = make([]ai.ContentPart, len(msg.Parts))
		for j, p := range msg.Parts {
			pc := p
			pc.Raw = append([]byte(nil), p.Raw...)
			if p.ToolCall != nil {
				tc := *p.ToolCall
				tc.Arguments = append([]byte(nil), p.ToolCall.Arguments...)
				pc.ToolCall = &tc
			}
			if p.ToolResult != nil {
				tr := *p.ToolResult
				pc.ToolResult = &tr
			}
			cp.Parts[j] = pc
		}
		out[i] = cp
	}
	return out
}

func cloneConversation(r ConversationRecord) ConversationRecord {
	out := r
	out.Messages = cloneMessages(r.Messages)
	return out
}

func cloneRun(r RunRecord) RunRecord {
	out := r
	out.ToolCalls = make([]ToolCallRecord, len(r.ToolCalls))
	for i, tc := range r.ToolCalls {
		c := tc
		c.Arguments = append([]byte(nil), tc.Arguments...)
		out.ToolCalls[i] = c
	}
	return out
}

func cloneSnapshot(s ProviderContextSnapshot) ProviderContextSnapshot {
	out := s
	out.OpaqueContext = slices.Clone(s.OpaqueContext)
	return out
}
