package aiagent

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ConversationStore persists provider-neutral history as the authoritative
// source of truth, independent of any RunID or provider compaction format.
type ConversationStore interface {
	Durable() bool
	GetOrCreate(ctx context.Context, key ConversationKey, now time.Time) (ConversationRecord, error)
	AppendMessagesCAS(ctx context.Context, key ConversationKey, expectedRevision int64, messages []ai.Message, updatedAt time.Time) (ConversationRecord, error)
}

// RunStore persists run state, sequential tool call records, and claim fencing.
type RunStore interface {
	Durable() bool
	Create(ctx context.Context, rec RunRecord) (RunRecord, error)
	Get(ctx context.Context, owner scope.ScopeRef, runID string) (RunRecord, error)
	SaveCAS(ctx context.Context, owner scope.ScopeRef, runID string, expectedRevision int64, rec RunRecord) (RunRecord, error)
}

// ProviderContextStore optionally persists invalidatable provider-specific
// context windows bound to (Provider, Model, AuthRevision, PolicyVersion, ContextRevision).
type ProviderContextStore interface {
	Get(ctx context.Context, key ProviderContextKey) (ProviderContextSnapshot, error)
	SaveCAS(ctx context.Context, key ProviderContextKey, expectedRevision int64, snap ProviderContextSnapshot) (ProviderContextSnapshot, error)
	Invalidate(ctx context.Context, key ProviderContextKey, updatedAt time.Time) error
}
