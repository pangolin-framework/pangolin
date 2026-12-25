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
