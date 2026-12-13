package ucharness

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// FaultResource implements uow.Resource (and wraps an optional inner Resource) with
// fault injection and call counting for Begin, Commit, CommitUnknown, Rollback, and disconnect.
type FaultResource struct {
	Inner uow.Resource
	Key   string

	mu               sync.Mutex
	beginErr         error
	commitErr        error
	commitUnknown    bool
	unknownCommitted bool
	rollbackErr      error
	disconnected     bool

	// Per-call hooks (if set, override static errors).
	OnBegin    func(attempt int64, opts uow.EffectiveOptions) error
	OnCommit   func(attempt int64) error
	OnRollback func(attempt int64) error

	BeginCount    atomic.Int64
	CommitCount   atomic.Int64
	RollbackCount atomic.Int64
}

// NewFaultResource creates a FaultResource optionally wrapping inner.
func NewFaultResource(inner uow.Resource) *FaultResource {
	key := "fault-resource"
	if inner != nil {
		if dk, ok := inner.(interface{ DatabaseKey() string }); ok {
			key = dk.DatabaseKey()
		}
	}
	return &FaultResource{Inner: inner, Key: key}
}

func (f *FaultResource) DatabaseKey() string {
	if f.Key != "" {
		return f.Key
	}
	return "fault-resource"
}

func (f *FaultResource) RequiresTransaction() bool {
	if f.Inner != nil {
		if rt, ok := f.Inner.(interface{ RequiresTransaction() bool }); ok {
			return rt.RequiresTransaction()
		}
	}
	return false
}

func (f *FaultResource) Capabilities() database.Capabilities {
	if f.Inner != nil {
		if dr, ok := f.Inner.(database.Resource); ok {
			return dr.Capabilities()
		}
	}
	return database.Capabilities{
		Backend:    "fault",
		Isolations: []uow.Isolation{uow.ReadCommitted, uow.RepeatableRead, uow.Serializable},
	}
}

func (f *FaultResource) Dialect() database.Dialect {
	if f.Inner != nil {
		if dr, ok := f.Inner.(database.Resource); ok {
			return dr.Dialect()
		}
	}
	return database.SQLiteDialect
}

func (f *FaultResource) InjectBeginErr(err error) {
	f.mu.Lock()
	f.beginErr = err
	f.mu.Unlock()
}

func (f *FaultResource) InjectCommitErr(err error) {
	f.mu.Lock()
	f.commitErr = err
	f.commitUnknown = false
	f.mu.Unlock()
}

func (f *FaultResource) InjectCommitUnknown(enabled bool) {
	f.mu.Lock()
	f.commitUnknown = enabled
	f.unknownCommitted = false
	f.mu.Unlock()
}

// InjectCommitUnknownOutcome completes the real transaction before losing its
// acknowledgement. Observer state, rather than the returned error, is the oracle.
func (f *FaultResource) InjectCommitUnknownOutcome(committed bool) {
	f.mu.Lock()
	f.commitUnknown = true
	f.unknownCommitted = committed
	f.mu.Unlock()
}

func (f *FaultResource) InjectRollbackErr(err error) {
	f.mu.Lock()
	f.rollbackErr = err
	f.mu.Unlock()
}

func (f *FaultResource) SetDisconnected(disconnected bool) {
	f.mu.Lock()
	f.disconnected = disconnected
	f.mu.Unlock()
}

func (f *FaultResource) Begin(ctx context.Context, opts uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	n := f.BeginCount.Add(1)
	f.mu.Lock()
	beginErr := f.beginErr
	disconnected := f.disconnected
	onBegin := f.OnBegin
	f.mu.Unlock()

	if disconnected {
		return ctx, nil, errors.New("fault: connection disconnected")
	}
	if onBegin != nil {
		if err := onBegin(n, opts); err != nil {
			return ctx, nil, err
		}
	}
	if beginErr != nil {
		return ctx, nil, beginErr
	}

	var innerTx uow.Transaction
	retCtx := ctx
	if f.Inner != nil {
		var err error
		retCtx, innerTx, err = f.Inner.Begin(ctx, opts)
		if err != nil {
			return ctx, nil, err
		}
	}
	return retCtx, &faultTx{parent: f, inner: innerTx}, nil
}

type faultTx struct {
	parent *FaultResource
	inner  uow.Transaction
}

func (tx *faultTx) Prepare(ctx context.Context) error {
	if inner, ok := tx.inner.(interface{ Prepare(context.Context) error }); ok {
		return inner.Prepare(ctx)
	}
	return nil
}

func (tx *faultTx) Release(ctx context.Context) error {
	if inner, ok := tx.inner.(interface{ Release(context.Context) error }); ok {
		return inner.Release(ctx)
	}
	return nil
}

func (tx *faultTx) CommitFailureOutcome(err error) uow.Outcome {
	if errors.Is(err, uow.ErrCommitUnknown) {
		return uow.Unknown
	}
	if inner, ok := tx.inner.(interface{ CommitFailureOutcome(error) uow.Outcome }); ok {
		return inner.CommitFailureOutcome(err)
	}
	return uow.RolledBack
}

func (tx *faultTx) Commit(ctx context.Context) error {
	n := tx.parent.CommitCount.Add(1)
	tx.parent.mu.Lock()
	commitErr := tx.parent.commitErr
	unknown := tx.parent.commitUnknown
	committed := tx.parent.unknownCommitted
	disconnected := tx.parent.disconnected
	onCommit := tx.parent.OnCommit
	tx.parent.mu.Unlock()

	if disconnected {
		if tx.inner != nil {
			_ = tx.inner.Rollback(ctx)
		}
		return fmt.Errorf("%w: connection dropped during commit", uow.ErrCommitUnknown)
	}
	if unknown {
		if tx.inner != nil {
			var err error
			if committed {
				err = tx.inner.Commit(ctx)
			} else {
				err = tx.inner.Rollback(ctx)
			}
			if err != nil {
				return fmt.Errorf("fault ground truth could not be established: %w", err)
			}
		}
		return fmt.Errorf("%w: injected unknown commit outcome", uow.ErrCommitUnknown)
	}
	if onCommit != nil {
		if err := onCommit(n); err != nil {
			if tx.inner != nil {
				_ = tx.inner.Rollback(ctx)
			}
			return err
		}
	}
	if commitErr != nil {
		if tx.inner != nil {
			_ = tx.inner.Rollback(ctx)
		}
		return commitErr
	}
	if tx.inner != nil {
		return tx.inner.Commit(ctx)
	}
	return nil
}

func (tx *faultTx) Rollback(ctx context.Context) error {
	n := tx.parent.RollbackCount.Add(1)
	tx.parent.mu.Lock()
	rbErr := tx.parent.rollbackErr
	onRb := tx.parent.OnRollback
	tx.parent.mu.Unlock()

	var innerErr error
	if tx.inner != nil {
		innerErr = tx.inner.Rollback(ctx)
	}
	if onRb != nil {
		if err := onRb(n); err != nil {
			return err
		}
	}
	if rbErr != nil {
		return rbErr
	}
	return innerErr
}
