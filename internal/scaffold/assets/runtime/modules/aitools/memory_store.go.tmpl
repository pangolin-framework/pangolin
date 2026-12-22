package aitools

import (
	"context"
	"fmt"
	"sync"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// MemoryApprovalStore is a concurrency-safe reference ApprovalStore intended
// strictly for tests or non-recoverable single-node executions. Durable() is
// always false so workflows requiring crash recovery fail closed.
type MemoryApprovalStore struct {
	mu      sync.Mutex
	records map[string]ApprovalRecord
}

// NewMemoryApprovalStore creates an empty in-memory ApprovalStore.
func NewMemoryApprovalStore() *MemoryApprovalStore {
	return &MemoryApprovalStore{records: map[string]ApprovalRecord{}}
}

func (m *MemoryApprovalStore) Durable() bool { return false }

func approvalKey(owner scope.ScopeRef, id string) string {
	return owner.TenantID + "|" + owner.Kind + "|" + owner.ID + "|" + id
}

func (m *MemoryApprovalStore) Create(_ context.Context, rec ApprovalRecord) (ApprovalRecord, error) {
	if rec.ApprovalID == "" || scope.Validate(rec.Owner) != nil || rec.ToolName == "" {
		return ApprovalRecord{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := approvalKey(rec.Owner, rec.ApprovalID)
	if _, dup := m.records[k]; dup {
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q already exists", ErrConflict, rec.ApprovalID)
	}
	if rec.Revision <= 0 {
		rec.Revision = 1
	}
	cp := cloneApprovalRecord(rec)
	m.records[k] = cp
	return cloneApprovalRecord(cp), nil
}

func (m *MemoryApprovalStore) Get(_ context.Context, owner scope.ScopeRef, approvalID string) (ApprovalRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[approvalKey(owner, approvalID)]
	if !ok {
		return ApprovalRecord{}, ErrNotFound
	}
	return cloneApprovalRecord(rec), nil
}

func (m *MemoryApprovalStore) Transition(_ context.Context, owner scope.ScopeRef, approvalID string, expectedRevision int64, update ApprovalTransitionUpdate) (ApprovalRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := approvalKey(owner, approvalID)
	cur, ok := m.records[k]
	if !ok {
		return ApprovalRecord{}, ErrNotFound
	}
	if cur.Revision != expectedRevision {
		return ApprovalRecord{}, ErrApprovalClaimConflict
	}
	if update.RequireClaim != "" && cur.ClaimToken != update.RequireClaim {
		return ApprovalRecord{}, ErrApprovalClaimConflict
	}
	cur.Status = update.Status
	cur.UpdatedAt = update.UpdatedAt
	cur.Revision++
	if update.DecidedBy != nil {
		p := *update.DecidedBy
		cur.DecidedBy = &p
	}
	if update.DecidedAt != nil {
		t := *update.DecidedAt
		cur.DecidedAt = &t
	}
	if update.DecisionReason != "" {
		cur.DecisionReason = update.DecisionReason
	}
	if update.ClaimToken != "" {
		cur.ClaimToken = update.ClaimToken
	}
	m.records[k] = cur
	return cloneApprovalRecord(cur), nil
}

func cloneApprovalRecord(r ApprovalRecord) ApprovalRecord {
	out := r
	out.EncryptedArgs = append([]byte(nil), r.EncryptedArgs...)
	if r.Actor != nil {
		p := *r.Actor
		out.Actor = &p
	}
	if r.DecidedBy != nil {
		p := *r.DecidedBy
		out.DecidedBy = &p
	}
	if r.DecidedAt != nil {
		t := *r.DecidedAt
		out.DecidedAt = &t
	}
	return out
}
