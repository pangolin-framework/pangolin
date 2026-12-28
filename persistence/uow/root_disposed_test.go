package uow

import (
	"context"
	"errors"
	"testing"
)

func TestOnRootDisposedRunsAfterCommitAndRollback(t *testing.T) {
	if err := OnRootDisposed(context.Background(), func(context.Context, Completion) error { return nil }); !errors.Is(err, ErrRequired) {
		t.Fatalf("outside UOW = %v, want ErrRequired", err)
	}
	if err := OnRootDisposed(context.Background(), nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("nil hook = %v, want ErrOptionsInvalid", err)
	}

	ctx := testContext(t)
	m, err := NewManager(testResource{tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}

	// Commit path: registered inside Required child, fires after root commits.
	var commitOrder []string
	var commitOutcome Outcome
	err = m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(rootCtx context.Context) error {
		return m.Within(rootCtx, Options{Mode: ReadWrite, Propagation: Required}, func(childCtx context.Context) error {
			return OnRootDisposed(childCtx, func(_ context.Context, c Completion) error {
				commitOrder = append(commitOrder, "disposed")
				commitOutcome = c.Outcome
				return nil
			})
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(commitOrder) != 1 || commitOutcome != Committed {
		t.Fatalf("commit path: order=%v outcome=%v, want [disposed] Committed", commitOrder, commitOutcome)
	}

	// Rollback path: outer transaction fails, hook still fires once with RolledBack.
	boom := errors.New("business rollback")
	var rbCalls int
	var rbOutcome Outcome
	err = m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(rootCtx context.Context) error {
		if err := OnRootDisposed(rootCtx, func(_ context.Context, c Completion) error {
			rbCalls++
			rbOutcome = c.Outcome
			return nil
		}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("rollback err = %v, want %v", err, boom)
	}
	if rbCalls != 1 || rbOutcome != RolledBack {
		t.Fatalf("rollback path: calls=%d outcome=%v, want 1 RolledBack", rbCalls, rbOutcome)
	}
}
