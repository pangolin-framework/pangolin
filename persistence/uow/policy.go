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
