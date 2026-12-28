package uow

import (
	"context"
	"errors"
	"testing"
)

func TestOnCompletedPackageHelper(t *testing.T) {
	if err := OnCompleted(context.Background(), func(context.Context, Completion) error { return nil }); !errors.Is(err, ErrRequired) {
		t.Fatalf("outside UOW OnCompleted = %v, want ErrRequired", err)
	}
	ctx := testContext(t)
	tx := &testTx{}
	m, err := NewManager(testResource{tx: tx}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var gotOutcome Outcome
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if err := OnCompleted(uCtx, nil); err == nil {
			t.Fatal("expected nil hook error")
		}
		return OnCompleted(uCtx, func(_ context.Context, c Completion) error {
			calls++
			gotOutcome = c.Outcome
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotOutcome != Committed {
		t.Fatalf("OnCompleted calls=%d outcome=%v, want 1 Committed", calls, gotOutcome)
	}
}

func TestPolicyHelpers(t *testing.T) {
	if RelatedTransactions(nil) != nil {
		t.Fatal("expected nil for nil root")
	}
	childCommit := &failure{id: "op-child-1", code: ErrCommitUnknown, outcome: Unknown}
	childClean := &failure{id: "op-child-2", code: errors.New("cleanup"), outcome: Unknown, cause: childCommit}
	root := &failure{id: "op-root", code: ErrRollbackOnly, outcome: RolledBack, cause: errors.Join(childClean)}
	rel := RelatedTransactions(root)
	if len(rel) != 2 {
		t.Fatalf("RelatedTransactions = %+v, want 2", rel)
	}
	seenCodes := map[string]bool{}
	for _, r := range rel {
		seenCodes[r.Code] = true
	}
	if !seenCodes["UOW_COMMIT_UNKNOWN"] || !seenCodes["UOW_CLEANUP_FAILED"] {
		t.Fatalf("unexpected codes: %+v", rel)
	}

	cause := errors.New("inner")
	lre := &LocalRollbackOnlyError{OperationID: "op1", ScopeID: "s1", Cause: cause}
	if !errors.Is(lre, ErrNestedRollbackOnly) || !errors.Is(lre, cause) || lre.Unwrap() != cause {
		t.Fatalf("LocalRollbackOnlyError unwrap/is failed: %v", lre)
	}

	if err := WithinHandler(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, ErrRequired) {
		t.Fatalf("WithinHandler outside UOW = %v", err)
	}
	if IsControl(context.Background()) {
		t.Fatal("IsControl outside UOW must be false")
	}
	ctx := testContext(t)
	m, err := NewManager(testResource{tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if err := CheckStatement(uCtx, "-- name: GetX\nSELECT 1;"); err != nil {
			t.Fatalf("valid SELECT failed: %v", err)
		}
		if err := CheckStatement(uCtx, "DROP TABLE x"); !errors.Is(err, ErrStatement) {
			t.Fatalf("DROP TABLE = %v, want ErrStatement", err)
		}
		return nil
	}); err != nil && !errors.Is(err, ErrStatement) {
		t.Fatal(err)
	}
}

type panicCleanupTx struct {
	testTx
	rollbackErr error
}

func (p panicCleanupTx) Rollback(context.Context) error {
	if p.rollbackErr != nil {
		return p.rollbackErr
	}
	panic("boom")
}

type releaseOnlyTx struct {
	testTx
	releaseErr error
	released   bool
}

func (r *releaseOnlyTx) Release(context.Context) error {
	r.released = true
	return r.releaseErr
}

func TestUOWManagerAndNestedErrorBranches(t *testing.T) {
	cleanupAbandonedTx(nil, nil, true, 0)
	cleanupAbandonedTx(nil, (*releaseOnlyTx)(nil), true, 0)
	cleanupAbandonedTx(context.Background(), &panicCleanupTx{}, true, 0)
	cleanupAbandonedTx(context.Background(), &panicCleanupTx{rollbackErr: errors.New("rb fail")}, true, 0)
	rel := &releaseOnlyTx{releaseErr: errors.New("rel fail")}
	cleanupAbandonedTx(context.Background(), rel, false, 0)
	if !rel.released {
		t.Fatal("expected Release called for non-transactional abandoned tx")
	}

	ctx := testContext(t)
	m, err := NewManager(testResource{tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	var savedView *view
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		savedView = currentView(uCtx)
		if err := WithinHandler(uCtx, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("WithinHandler inside UOW failed: %v", err)
		}
		if err := savedView.SaveChanges(context.Background()); !errors.Is(err, ErrClosed) {
			t.Fatalf("SaveChanges wrong ctx: %v", err)
		}
		if err := savedView.OnFailed(func(context.Context, Completion) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := savedView.OnDisposed(func(context.Context, Completion) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := CheckStatement(uCtx, "SELECT 1; SELECT 2"); !errors.Is(err, ErrStatement) {
			t.Fatalf("multi-statement should fail: %v", err)
		}
		if err := CheckStatement(uCtx, "SELECT /* comment */ 1"); !errors.Is(err, ErrStatement) {
			t.Fatalf("block comment should fail: %v", err)
		}
		if err := savedView.SetRollbackOnly(nil); err != nil {
			t.Fatal(err)
		}
		if err := savedView.SaveChanges(uCtx); !errors.Is(err, ErrRollbackOnly) {
			t.Fatalf("SaveChanges after rollback-only: %v", err)
		}
		if err := ForceRootRollback(uCtx, errors.New("second")); err != nil {
			t.Fatal(err)
		}
		return nil
	}); !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("expected ErrRollbackOnly, got %v", err)
	}
	// Closed view guards.
	if err := savedView.SetRollbackOnly(nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed SetRollbackOnly: %v", err)
	}
	if err := savedView.OnCompleted(func(context.Context, Completion) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed OnCompleted: %v", err)
	}
	if err := RollbackStatus(scopeVar.With(ctx, savedView)); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed RollbackStatus: %v", err)
	}
	if err := ForceRootRollback(scopeVar.With(ctx, savedView), nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed ForceRootRollback: %v", err)
	}
	// Nested local rollback status & SetRollbackOnly with nil cause.
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		return nested(uCtx, func(context.Context, string) error { return nil }, nil, func(nCtx context.Context) error {
			nv := currentView(nCtx)
			if err := nv.SetRollbackOnly(nil); err != nil {
				return err
			}
			if err := RollbackStatus(nCtx); !errors.Is(err, ErrNestedRollbackOnly) {
				t.Fatalf("nested RollbackStatus: %v", err)
			}
			if err := nv.guardLocked(); !errors.Is(err, ErrNestedRollbackOnly) {
				t.Fatalf("nested guardLocked: %v", err)
			}
			return errors.New("abort nested")
		})
	}); err == nil {
		t.Fatal("expected nested rollback error")
	}
	// NewManager rejects nil resource & invalid options.
	if _, err := NewManager(nil, defaults()); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatal("nil resource")
	}
	if _, err := NewManager(testResource{tx: &testTx{}}, DefaultOptions{}); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatal("invalid defaults")
	}
	// Invalid CheckStatement with nil view returns nil.
	if err := CheckStatement(context.Background(), "DROP TABLE x"); err != nil {
		t.Fatalf("outside UOW CheckStatement should no-op: %v", err)
	}
	// Unscoped RegisterPending / NestedRollbackError.
	nre := &NestedRollbackError{ScopeID: "s1", Cause: errors.New("inner")}
	if !errors.Is(nre, ErrNestedRolledBack) || nre.Error() == "" || nre.Unwrap() == nil {
		t.Fatalf("NestedRollbackError mismatch: %v", nre)
	}
}

type fifoAttachResource struct {
	q  *ManagedFIFO[string]
	tx *testTx
}

func (r fifoAttachResource) Begin(ctx context.Context, _ EffectiveOptions) (context.Context, Transaction, error) {
	return r.q.Attach(ctx), r.tx, nil
}

func TestManagedFIFOAttachMergePendingAndSavepointErrors(t *testing.T) {
	q := NewManagedFIFO[string](2, nil)
	ctx := testContext(t)
	m, err := NewManager(fifoAttachResource{q: q, tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}

	// Attach during bindingPhase, Append, nested merge, Next drain, empty close, ErrClosed.
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if err := q.Append(uCtx, "a"); err != nil {
			return err
		}
		// Attach after bindingPhase marks rollback; test in separate UOW below.
		if err := nested(uCtx, func(context.Context, string) error { return nil }, nil, func(nCtx context.Context) error {
			return q.Append(nCtx, "b")
		}); err != nil {
			return err
		}
		if v, ok, err := q.Next(uCtx); err != nil || !ok || v != "a" {
			t.Fatalf("first Next = %q %v %v", v, ok, err)
		}
		if v, ok, err := q.Next(uCtx); err != nil || !ok || v != "b" {
			t.Fatalf("second Next = %q %v %v", v, ok, err)
		}
		if _, ok, err := q.Next(uCtx); err != nil || ok {
			t.Fatalf("empty Next close = %v %v", ok, err)
		}
		if _, _, err := q.Next(uCtx); !errors.Is(err, ErrClosed) {
			t.Fatalf("Next after close = %v, want ErrClosed", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Savepoint exec failures (SAVEPOINT, ROLLBACK TO SAVEPOINT, RELEASE SAVEPOINT).
	spBoom := errors.New("sp fail")
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		nerr := nested(uCtx, func(context.Context, string) error { return spBoom }, nil, func(context.Context) error { return nil })
		if !errors.Is(nerr, ErrRollbackOnly) && !errors.Is(nerr, spBoom) {
			t.Fatalf("expected SAVEPOINT failure, got %v", nerr)
		}
		return nerr
	}); !errors.Is(err, ErrRollbackOnly) && !errors.Is(err, spBoom) {
		t.Fatalf("expected SAVEPOINT rollback from Within, got %v", err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		nerr := nested(uCtx, func(_ context.Context, sql string) error {
			if len(sql) > 8 && sql[:8] == "ROLLBACK" {
				return spBoom
			}
			return nil
		}, nil, func(context.Context) error { return errors.New("cb fail") })
		if !errors.Is(nerr, ErrRollbackOnly) && !errors.Is(nerr, spBoom) {
			t.Fatalf("expected ROLLBACK TO SAVEPOINT failure, got %v", nerr)
		}
		return nerr
	}); !errors.Is(err, ErrRollbackOnly) && !errors.Is(err, spBoom) {
		t.Fatalf("expected ROLLBACK TO SAVEPOINT rollback from Within, got %v", err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		nerr := nested(uCtx, func(_ context.Context, sql string) error {
			if len(sql) > 7 && sql[:7] == "RELEASE" {
				return spBoom
			}
			return nil
		}, nil, func(context.Context) error { return nil })
		if !errors.Is(nerr, ErrRollbackOnly) && !errors.Is(nerr, spBoom) {
			t.Fatalf("expected RELEASE SAVEPOINT failure, got %v", nerr)
		}
		return nerr
	}); !errors.Is(err, ErrRollbackOnly) && !errors.Is(err, spBoom) {
		t.Fatalf("expected RELEASE SAVEPOINT rollback from Within, got %v", err)
	}

	// Nested maxNested depth exceeded & Attach outside bindingPhase.
	d := defaults()
	d.MaxNestedDepth = 1
	mShallow, err := NewManager(fifoAttachResource{q: q, tx: &testTx{}}, d)
	if err != nil {
		t.Fatal(err)
	}
	if err := mShallow.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		return nested(uCtx, func(context.Context, string) error { return nil }, nil, func(n1 context.Context) error {
			if derr := nested(n1, func(context.Context, string) error { return nil }, nil, func(context.Context) error { return nil }); !errors.Is(derr, ErrDepthExceeded) {
				t.Fatalf("expected ErrDepthExceeded, got %v", derr)
			}
			return nil
		})
	}); err != nil {
		t.Fatalf("expected outer UOW commit after caught ErrDepthExceeded, got %v", err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if got := q.Attach(uCtx); got != uCtx {
			t.Fatal("Attach outside bindingPhase must return original ctx")
		}
		return nil
	}); !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("Attach outside bindingPhase must mark rollback-only, got %v", err)
	}

	// RegisterPending + SaveChanges flush & validation.
	if _, err := RegisterPending[string](nil, "p", func(context.Context, string) error { return nil }); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatal("nil registry")
	}
	reg := NewRegistry()
	var flushed []string
	p, err := RegisterPending(reg, "writes", func(_ context.Context, s string) error {
		flushed = append(flushed, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterPending(reg, "writes", func(context.Context, string) error { return nil }); !errors.Is(err, ErrDuplicateResource) {
		t.Fatal("duplicate pending")
	}
	mPending, err := NewManager(pendingAttachResource{entries: reg.entries, tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	mp := mPending.(*manager)
	mp.pending = reg.pending
	if err := mPending.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if err := p.Append(uCtx, "x1"); err != nil {
			return err
		}
		return currentView(uCtx).SaveChanges(uCtx)
	}); err != nil {
		t.Fatal(err)
	}
	if len(flushed) != 1 || flushed[0] != "x1" {
		t.Fatalf("flushed = %v, want [x1]", flushed)
	}
	// RegisterPending write error propagates through SaveChanges/flushWork.
	pErr := errors.New("write boom")
	regErr := NewRegistry()
	pe, err := RegisterPending(regErr, "werr", func(context.Context, string) error { return pErr })
	if err != nil {
		t.Fatal(err)
	}
	mPendingErr, err := NewManager(pendingAttachResource{entries: regErr.entries, tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	mPendingErr.(*manager).pending = regErr.pending
	if err := mPendingErr.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if aerr := pe.Append(uCtx, "bad"); aerr != nil {
			return aerr
		}
		return currentView(uCtx).SaveChanges(uCtx)
	}); !errors.Is(err, pErr) {
		t.Fatalf("expected pErr from flushWork, got %v", err)
	}
	// Parent view addHook/guardLocked while nested child is active; AfterCommit skipped on rollback.
	hookRan := false
	rbErr := errors.New("force rb")
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		pv := currentView(uCtx)
		if herr := pv.OnCompleted(nil); !errors.Is(herr, ErrOptionsInvalid) {
			t.Fatalf("nil OnCompleted = %v, want ErrOptionsInvalid", herr)
		}
		if herr := AfterCommit(uCtx, func(context.Context) error { hookRan = true; return nil }); herr != nil {
			return herr
		}
		nerr := nested(uCtx, func(context.Context, string) error { return nil }, nil, func(nCtx context.Context) error {
			if berr := pv.OnCompleted(func(context.Context, Completion) error { return nil }); !errors.Is(berr, ErrBusy) {
				t.Fatalf("parent OnCompleted during nested = %v, want ErrBusy", berr)
			}
			if dnerr := nested(nCtx, func(context.Context, string) error { return nil }, nil, func(context.Context) error { return nil }); dnerr != nil {
				return dnerr
			}
			return errors.New("rb")
		})
		if !errors.Is(nerr, ErrNestedRolledBack) && !errors.Is(nerr, ErrRollbackOnly) {
			t.Fatalf("unexpected nested error: %v", nerr)
		}
		return rbErr
	}); !errors.Is(err, rbErr) && !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if hookRan {
		t.Fatal("AfterCommit must not run on rollback")
	}
	// Append outside UOW, CheckResource, Fail nil.
	if err := q.Append(ctx, "nope"); !errors.Is(err, ErrRequired) {
		t.Fatalf("Append outside UOW: %v", err)
	}
	if err := CheckResource(ctx, "", false); !errors.Is(err, ErrRequired) {
		t.Fatalf("CheckResource outside UOW: %v", err)
	}
	if err := Fail(ctx, nil); err != nil {
		t.Fatalf("Fail nil: %v", err)
	}
	// Nested panic recovers, rolls back, and rethrows.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected nested panic rethrown")
			}
		}()
		if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
			return nested(uCtx, func(context.Context, string) error { return nil }, nil, func(context.Context) error {
				panic("nested boom")
			})
		}); err != nil {
			t.Errorf("unexpected error before panic: %v", err)
		}
	}()
	// Closed view addHook/OnCompleted & ReadOnly nested check.
	if err := m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		if err := CheckResource(uCtx, "other-db", false); !errors.Is(err, ErrResourceMismatch) {
			t.Fatalf("expected ErrResourceMismatch, got %v", err)
		}
		if err := CheckStatement(uCtx, "SELECT -- comment\n1"); !errors.Is(err, ErrStatement) {
			t.Fatalf("line comment should fail: %v", err)
		}
		return nested(uCtx, func(context.Context, string) error { return nil }, nil, func(nCtx context.Context) error {
			if herr := currentView(nCtx).OnCompleted(func(context.Context, Completion) error { return nil }); herr != nil {
				return herr
			}
			return errors.New("discard hook")
		})
	}); !errors.Is(err, ErrNestedRolledBack) && !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("expected nested/rollback error, got %v", err)
	}
	cCtx, cancel := context.WithCancel(ctx)
	if err := m.Within(cCtx, Options{Mode: ReadWrite, Transaction: Transactional}, func(uCtx context.Context) error {
		return nested(uCtx, func(context.Context, string) error { return nil }, nil, func(context.Context) error {
			cancel()
			return nil
		})
	}); !errors.Is(err, context.Canceled) && !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("expected cancel/rollback error, got %v", err)
	}
}

type pendingAttachResource struct {
	entries []func(context.Context) context.Context
	tx      *testTx
}

func (r pendingAttachResource) Begin(ctx context.Context, _ EffectiveOptions) (context.Context, Transaction, error) {
	for _, entry := range r.entries {
		ctx = entry(ctx)
	}
	return ctx, r.tx, nil
}

func TestWriteAfterRootDisposedSurvivesRollback(t *testing.T) {
	ctx := testContext(t)
	if err := WriteAfterRootDisposed(ctx, nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatal(err)
	}
	if err := WriteAfterRootDisposed(ctx, func(context.Context) error { return nil }); !errors.Is(err, ErrRequired) {
		t.Fatal(err)
	}
	m, err := NewManager(testResource{tx: &testTx{}}, defaults())
	if err != nil {
		t.Fatal(err)
	}
	abort := errors.New("abort")
	calls := 0
	err = m.Within(ctx, Options{Mode: ReadWrite, Transaction: Transactional}, func(tx context.Context) error {
		if err := WriteAfterRootDisposed(tx, func(c context.Context) error {
			calls++
			if !InWriteTransaction(c) || InWriteTransaction(tx) || c.Err() != nil {
				t.Error("expected independent writable transaction after disposal")
			}
			return nil
		}); err != nil {
			return err
		}
		if calls != 0 {
			t.Fatal("ran before rollback")
		}
		return abort
	})
	if !errors.Is(err, abort) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
