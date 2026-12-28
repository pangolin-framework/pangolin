package uow

import (
	"context"
	"errors"

	"strings"
)

var ErrNestedRolledBack = errors.New("NESTED_ROLLED_BACK")
var ErrNestedRollbackOnly = errors.New("NESTED_ROLLBACK_ONLY")
var ErrStatement = errors.New("UOW_UNSUPPORTED_STATEMENT")

func (v *view) live() bool {
	for ; v != nil; v = v.parent {
		if !v.active || !v.root.active {
			return false
		}
	}
	return true
}
func (r *operation) lost() { r.mu.Lock(); defer r.mu.Unlock(); r.uncertain = true }
func WithinHandler(c context.Context, fn func(context.Context) error) error {
	v := currentView(c)
	if v == nil {
		return ErrRequired
	}
	return v.root.owner.Within(c, Options{}, fn)
}

// OnCompleted registers a post-commit hook on the active UOW scope in c.
func OnCompleted(c context.Context, fn func(context.Context, Completion) error) error {
	v := currentView(c)
	if v == nil {
		return ErrRequired
	}
	return v.OnCompleted(fn)
}

// OnRootDisposed registers fn on the root operation's OnDisposed hook list,
// ensuring fn runs strictly after the root transaction commits or rolls back
// and releases its database connection and lock, even when registered inside a
// Required or Nested child scope.
func OnRootDisposed(c context.Context, fn func(context.Context, Completion) error) error {
	if c == nil || fn == nil {
		return ErrOptionsInvalid
	}
	v := currentView(c)
	if v == nil {
		return ErrRequired
	}
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !v.live() {
		return fail(ErrClosed, r.id, NotStarted, nil)
	}
	if r.completing && !((v.completion || isCompleting(c, r)) && !r.sealed) {
		return fail(ErrBusy, r.id, NotStarted, nil)
	}
	if e := v.guardLocked(); e != nil {
		return e
	}
	r.hooks[2] = append(r.hooks[2], fn)
	return nil
}

// WriteAfterRootDisposed schedules an independent write after the root releases
// its resources, regardless of its outcome. The new operation admits the original
// binding again and uses the observer deadline. Errors follow observer policy.
func WriteAfterRootDisposed(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil || fn == nil {
		return ErrOptionsInvalid
	}
	v := currentView(ctx)
	if v == nil {
		return ErrRequired
	}
	mgr := v.root.owner
	detached := context.WithoutCancel(Detach(ctx))
	return OnRootDisposed(ctx, func(hctx context.Context, _ Completion) error {
		deadline, ok := hctx.Deadline()
		if !ok {
			return ErrOptionsInvalid
		}
		c, cancel := context.WithDeadline(detached, deadline)
		defer cancel()
		return mgr.Within(c, Options{Mode: ReadWrite, Transaction: Transactional}, fn)
	})
}

// InWriteTransaction reports whether ctx carries a live ReadWrite root unit of
// work (including Required ReadOnly child views joined inside a ReadWrite root).
// Callers use this to bypass caches for Read-Your-Own-Writes consistency and
// avoid caching uncommitted data.
func InWriteTransaction(c context.Context) bool {
	v := currentView(c)
	if v == nil {
		return false
	}
	v.root.mu.Lock()
	defer v.root.mu.Unlock()
	return v.live() && v.root.options.Mode == ReadWrite
}

// AfterCommit runs fn only after the active unit of work commits successfully.
// When no UOW is active on ctx, fn runs immediately. Rollbacks and unknown
// outcomes skip fn so uncommitted mutations never poison or evict shared state.
func AfterCommit(c context.Context, fn func(context.Context) error) error {
	if c == nil || fn == nil {
		return ErrOptionsInvalid
	}
	v := currentView(c)
	if v == nil {
		return fn(c)
	}
	return v.OnCompleted(func(hctx context.Context, comp Completion) error {
		if comp.Outcome == Committed {
			return fn(hctx)
		}
		return nil
	})
}

type Related struct {
	OperationID string `json:"operationId"`
	Outcome     string `json:"outcome"`
	Code        string `json:"transactionCode"`
}

func RelatedTransactions(root Error) []Related {
	if root == nil {
		return nil
	}
	seen := map[string]bool{root.OperationID(): true}
	var result []Related
	pending := []error{root.Unwrap()}
	for len(pending) != 0 {
		i := len(pending) - 1
		e := pending[i]
		pending = pending[:i]
		if f, ok := e.(*failure); ok && f.outcome == Unknown && !seen[f.id] && f.id != "" {
			seen[f.id] = true
			code := "UOW_CLEANUP_FAILED"
			if f.code == ErrCommitUnknown {
				code = "UOW_COMMIT_UNKNOWN"
			}
			result = append(result, Related{f.id, "unknown", code})
		}
		switch x := e.(type) {
		case interface{ Unwrap() []error }:
			pending = append(pending, x.Unwrap()...)
		case interface{ Unwrap() error }:
			pending = append(pending, x.Unwrap())
		}
	}
	return result
}

// CheckStatement permits one DML statement. SQL is still trusted application code,
// and the application role must have DML-only grants.
func CheckStatement(c context.Context, q string) error {
	v := currentView(c)
	if v == nil || v.control {
		return nil
	}
	q = strings.TrimSpace(q)
	if strings.HasPrefix(q, "-- name:") {
		_, q, _ = strings.Cut(q, "\n")
	}
	q = strings.TrimSuffix(strings.TrimSpace(q), ";")
	words := strings.Fields(q)
	if len(words) > 1 && !strings.ContainsAny(q, ";\x00") && !strings.Contains(q, "/*") && !strings.Contains(q, "--") {
		switch strings.ToUpper(words[0]) {
		case "WITH", "SELECT", "UPDATE", "INSERT", "DELETE":
			return nil
		}
	}
	return Fail(c, ErrStatement)
}
func IsControl(c context.Context) bool {
	v := currentView(c)
	return v != nil && v.control
}

var ErrNestedUnsupported = errors.New("UOW_NESTED_UNSUPPORTED")

func limit(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}

type LocalRollbackOnlyError struct {
	OperationID, ScopeID string
	Cause                error
}

func (e *LocalRollbackOnlyError) Error() string {
	return ErrNestedRollbackOnly.Error() + ": " + e.ScopeID
}
func (e *LocalRollbackOnlyError) Unwrap() error        { return e.Cause }
func (e *LocalRollbackOnlyError) Is(target error) bool { return target == ErrNestedRollbackOnly }
