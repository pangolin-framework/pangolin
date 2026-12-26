package cache

import (
	"context"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

type requestMemo struct {
	mu      sync.RWMutex
	entries map[Key]any
}

var memoVar = ambient.New[*requestMemo]()

// MemoSlot returns the ambient slot carrying per-request memoization so
// lifecycle boundaries such as uow.Detach can clear it explicitly.
func MemoSlot() ambient.Slot {
	return memoVar
}

// WithRequestMemo returns a derived context carrying an isolated per-request
// memoization table. If ctx already carries an active memo, it is returned
// unchanged so nested entrypoints (for example middleware + Endpoints.admit)
// share the same request memo. Use ClearRequestMemo to isolate boundaries.
func WithRequestMemo(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if m, ok := memoVar.Current(ctx); ok && m != nil {
		return ctx
	}
	return memoVar.With(ctx, &requestMemo{entries: make(map[Key]any)})
}

// ClearRequestMemo returns a derived context with any active per-request memo
// cleared, without mutating parent contexts.
func ClearRequestMemo(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return memoVar.Clear(ctx)
}

// MemoGet reads a typed entry from the per-request memo installed on ctx.
func MemoGet[T any](ctx context.Context, k Key) (T, bool) {
	var zero T
	m, ok := memoVar.Current(ctx)
	if !ok || m == nil {
		return zero, false
	}
	m.mu.RLock()
	raw, exists := m.entries[k]
	m.mu.RUnlock()
	if !exists {
		return zero, false
	}
	typed, ok := raw.(T)
	if !ok {
		return zero, false
	}
	return typed, true
}

// MemoSet stores a typed entry in the per-request memo installed on ctx.
// It is a safe no-op when no memo is active (protecting context.Background).
func MemoSet[T any](ctx context.Context, k Key, val T) {
	m, ok := memoVar.Current(ctx)
	if !ok || m == nil {
		return
	}
	m.mu.Lock()
	m.entries[k] = val
	m.mu.Unlock()
}

// MemoDelete removes keys from the per-request memo installed on ctx.
func MemoDelete(ctx context.Context, keys ...Key) {
	m, ok := memoVar.Current(ctx)
	if !ok || m == nil || len(keys) == 0 {
		return
	}
	m.mu.Lock()
	for _, k := range keys {
		delete(m.entries, k)
	}
	m.mu.Unlock()
}
