package ucharness

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// InQuery runs fn the way a transport Query policy does: inside a ReadOnly
// UOW, so PostgreSQL FORCE RLS sees the transaction-local scope of the app
// role. A store called outside any UOW runs on the bare pool without scope
// settings and, as the real app role, sees no tenant rows at all.
func InQuery[T any](mgr uow.UnitOfWorkManager, ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	var out T
	err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var err error
		out, err = fn(work)
		return err
	})
	return out, err
}

// InCommand runs fn the way a transport Command policy does: inside a
// ReadWrite UOW that commits only when fn succeeds.
func InCommand[T any](mgr uow.UnitOfWorkManager, ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	var out T
	err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var err error
		out, err = fn(work)
		return err
	})
	return out, err
}

// Exec is InCommand for operations without a result.
func Exec(mgr uow.UnitOfWorkManager, ctx context.Context, fn func(context.Context) error) error {
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, fn)
}
