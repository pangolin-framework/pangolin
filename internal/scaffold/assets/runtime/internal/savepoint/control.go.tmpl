// Package savepoint bridges the manager and trusted database adapters.
package savepoint

import "context"

type Control struct {
	Execute   func(context.Context, string) error
	Duplicate func(error) bool
}

// With transfers the capability from Begin to the root manager. The manager
// masks it before handing the context to the application.
type key struct{}

func With(ctx context.Context, c Control) context.Context { return context.WithValue(ctx, key{}, c) }
func From(ctx context.Context) Control                    { c, _ := ctx.Value(key{}).(Control); return c }

// StatementError distinguishes executor feedback from arbitrary Fail calls.
type StatementError struct{ Cause error }

func (e StatementError) Error() string { return e.Cause.Error() }
func (e StatementError) Unwrap() error { return e.Cause }
