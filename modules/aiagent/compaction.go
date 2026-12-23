package aiagent

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/modules/ai"
)

// ContextMatches reports whether snap was produced under the exact same
// (Provider, Model, AuthRevision, PolicyVersion) tuple.
func ContextMatches(snap ProviderContextSnapshot, binding ContextBinding) bool {
	if len(snap.OpaqueContext) == 0 {
		return false
	}
	return snap.Provider == binding.Provider &&
		snap.Model == binding.Model &&
		snap.AuthRevision == binding.AuthRevision &&
		snap.PolicyVersion == binding.PolicyVersion
}

// loadValidContext returns snap only when it matches binding exactly; on any
// mismatch (revocation, role change, model/provider swap, policy change) it
// invalidates the stale snapshot and returns nil so the runner rebuilds from
// still-authorized neutral ConversationStore history.
func (r *Runner) loadValidContext(ctx context.Context, key ProviderContextKey, binding ContextBinding) ([]byte, int64, bool, error) {
	if isNilInterface(r.cfg.ContextStore) {
		return nil, 0, false, nil
	}
	snap, err := r.cfg.ContextStore.Get(ctx, key)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, 0, false, nil
		}
		return nil, 0, false, err
	}
	if !ContextMatches(snap, binding) {
		_ = r.cfg.ContextStore.Invalidate(ctx, key, r.cfg.Clock.Now().UTC())
		return nil, 0, true, nil
	}
	return snap.OpaqueContext, snap.Revision, false, nil
}

// Compact executes explicit provider compaction outside any UOW and updates
// ProviderContextStore via CAS. Failures or conflicts preserve the latest valid
// snapshot and never overwrite it with empty context.
func (r *Runner) Compact(ctx context.Context, key ConversationKey, binding ContextBinding, instructions string) (ProviderContextSnapshot, error) {
	if isNilInterface(r.cfg.Compactor) {
		return ProviderContextSnapshot{}, ai.ErrCapabilityMissing
	}
	if isNilInterface(r.cfg.ContextStore) {
		return ProviderContextSnapshot{}, ErrInvalid
	}
	if err := r.assertNoActiveUOW(ctx); err != nil {
		return ProviderContextSnapshot{}, err
	}
	now := r.cfg.Clock.Now().UTC()
	conv, err := r.cfg.Conversations.GetOrCreate(ctx, key, now)
	if err != nil {
		return ProviderContextSnapshot{}, err
	}
	ctxKey := ProviderContextKey{
		Owner:          key.Owner,
		Principal:      key.Principal,
		WorkspaceID:    key.WorkspaceID,
		ConversationID: key.ConversationID,
	}
	opaque, expectedRev, _, err := r.loadValidContext(ctx, ctxKey, binding)
	if err != nil {
		return ProviderContextSnapshot{}, err
	}
	cmpResp, err := r.cfg.Compactor.Compact(ctx, ai.CompactRequest{
		Model:         binding.Model,
		Instructions:  instructions,
		Messages:      conv.Messages,
		OpaqueContext: opaque,
	})
	if err != nil {
		return ProviderContextSnapshot{}, err
	}
	if len(cmpResp.OpaqueContext) == 0 {
		return ProviderContextSnapshot{}, ErrInvalid
	}
	savedAt := r.cfg.Clock.Now().UTC()
	return r.cfg.ContextStore.SaveCAS(ctx, ctxKey, expectedRev, ProviderContextSnapshot{
		Key:           ctxKey,
		Provider:      binding.Provider,
		Model:         binding.Model,
		AuthRevision:  binding.AuthRevision,
		PolicyVersion: binding.PolicyVersion,
		OpaqueContext: cmpResp.OpaqueContext,
		CompactedAt:   savedAt,
		UpdatedAt:     savedAt,
	})
}
