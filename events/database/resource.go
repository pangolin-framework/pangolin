// Package database composes driver-neutral event completion and Outbox/Inbox
// queue stores across PostgreSQL, MySQL, and SQLite.
package database

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Resource decorates any uow.Resource (PostgreSQL, MySQL, or SQLite) with
// transactional local-event draining and Outbox staging before commit.
type Resource struct {
	Base      uow.Resource
	Local     *local.Bus
	Publisher *outbox.Publisher
	Before    []func(context.Context) error
}

func (r *Resource) DatabaseKey() string {
	if b, ok := r.Base.(interface{ DatabaseKey() string }); ok {
		return b.DatabaseKey()
	}
	return fmt.Sprintf("events:%p", r)
}
func (r *Resource) RequiresTransaction() bool {
	if b, ok := r.Base.(interface{ RequiresTransaction() bool }); ok {
		return b.RequiresTransaction()
	}
	return true
}
func (r *Resource) Capabilities() dbport.Capabilities {
	if b, ok := r.Base.(dbport.Resource); ok {
		return b.Capabilities()
	}
	return dbport.Capabilities{}
}
func (r *Resource) Dialect() dbport.Dialect {
	if b, ok := r.Base.(dbport.Resource); ok {
		return b.Dialect()
	}
	return dbport.PostgresDialect
}
func isNilTx(tx uow.Transaction) bool {
	if tx == nil {
		return true
	}
	v := reflect.ValueOf(tx)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func cleanupBaseTx(base context.Context, tx uow.Transaction, transactional bool) {
	if isNilTx(tx) {
		return
	}
	if base == nil {
		base = context.Background()
	}
	cleanup, done := context.WithTimeout(context.WithoutCancel(base), 5*time.Second)
	defer done()
	if transactional {
		_ = tx.Rollback(cleanup)
		return
	}
	if releaser, ok := tx.(interface{ Release(context.Context) error }); ok {
		_ = releaser.Release(cleanup)
	}
}

func (r *Resource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if r.Base == nil {
		return nil, nil, uow.ErrOptionsInvalid
	}
	origCtx := ctx
	ctx, tx, err := r.Base.Begin(ctx, o)
	if err != nil {
		cleanupBaseTx(origCtx, tx, o.Transactional)
		return nil, nil, err
	}
	if ctx == nil || isNilTx(tx) {
		cleanupBaseTx(origCtx, tx, o.Transactional)
		return nil, nil, uow.ErrOptionsInvalid
	}
	t := &transaction{Transaction: tx, before: append([]func(context.Context) error(nil), r.Before...)}
	if r.Local != nil {
		ctx, t.local = r.Local.Attach(ctx)
	}
	if r.Publisher != nil {
		ctx, t.outbox = r.Publisher.Attach(ctx)
	}
	return ctx, t, nil
}

type transaction struct {
	uow.Transaction
	local  *local.Queue
	outbox *outbox.Queue
	before []func(context.Context) error
}

func (t *transaction) Flush(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Flush(context.Context) error }); ok {
		return f.Flush(ctx)
	}
	return nil
}
func (t *transaction) BeforeCommit(ctx context.Context) error {
	if t.local != nil {
		flush := t.Flush
		if sc, ok := uow.Current(ctx); ok {
			flush = sc.SaveChanges
		}
		if err := t.local.Drain(ctx, flush); err != nil {
			return err
		}
	}
	if f, ok := t.Transaction.(interface{ BeforeCommit(context.Context) error }); ok {
		if err := f.BeforeCommit(ctx); err != nil {
			return err
		}
	}
	if t.outbox != nil {
		if err := t.outbox.Flush(ctx); err != nil {
			return err
		}
	}
	for _, f := range t.before {
		if f == nil {
			return uow.ErrOptionsInvalid
		}
		if err := f(ctx); err != nil {
			return err
		}
	}
	return nil
}
func (t *transaction) Prepare(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Prepare(context.Context) error }); ok {
		return f.Prepare(ctx)
	}
	return nil
}
func (t *transaction) Release(ctx context.Context) error {
	if f, ok := t.Transaction.(interface{ Release(context.Context) error }); ok {
		return f.Release(ctx)
	}
	return nil
}
func (t *transaction) CommitFailureOutcome(err error) uow.Outcome {
	if f, ok := t.Transaction.(interface{ CommitFailureOutcome(error) uow.Outcome }); ok {
		return f.CommitFailureOutcome(err)
	}
	return uow.Unknown
}
