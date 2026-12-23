package uow

import (
	"context"
	"errors"
	"strings"
	"testing"

	vo "github.com/pangolin-framework/pangolin/domain"
)

type testManagedVO struct {
	vo.ValueObject
	n int
}

func (v testManagedVO) Validate() error {
	if v.n < 0 {
		return errors.New("negative vo")
	}
	return nil
}

type badManagedVO struct {
	vo.ValueObject
	items []int
}

func (badManagedVO) Validate() error { return nil }

type staticResolver struct {
	res Resource
	err error
}

func (r staticResolver) Resolve(context.Context) (Resource, error) {
	return r.res, r.err
}

type panicParticipant struct{}

func (panicParticipant) prepare() error { return nil }
func (panicParticipant) install()       {}
func (panicParticipant) dispose() error { panic("dispose boom") }

func TestValueResourceAndManagedVO(t *testing.T) {
	reg := NewRegistry()
	if _, err := ValueResource[testManagedVO](reg, "nil-merge", testManagedVO{n: 1}, nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil merge, got %v", err)
	}
	if _, err := ValueResource[badManagedVO](reg, "bad-vo", badManagedVO{}, func(_, b badManagedVO) (badManagedVO, error) { return b, nil }); !errors.Is(err, vo.Invalid) {
		t.Fatalf("expected vo.Invalid for uncertified VO, got %v", err)
	}
	if _, err := ValueResource[testManagedVO](reg, "bad-seed", testManagedVO{n: -1}, func(_, b testManagedVO) (testManagedVO, error) { return b, nil }); err == nil {
		t.Fatal("expected invalid seed error")
	}

	mergeReject := errors.New("merge rejected")
	h, err := ValueResource(reg, "score", testManagedVO{n: 10}, func(prev, cur testManagedVO) (testManagedVO, error) {
		if cur.n == 99 {
			return testManagedVO{}, mergeReject
		}
		if cur.n == 88 {
			return testManagedVO{n: -5}, nil
		}
		return testManagedVO{n: prev.n + cur.n}, nil
	})
	if err != nil {
		t.Fatalf("ValueResource: %v", err)
	}
	if _, err := ValueResource(reg, "score", testManagedVO{n: 1}, func(_, b testManagedVO) (testManagedVO, error) { return b, nil }); !errors.Is(err, ErrDuplicateResource) {
		t.Fatalf("expected ErrDuplicateResource, got %v", err)
	}

	// Outside UOW
	if _, err := h.Load(context.Background()); !errors.Is(err, ErrRequired) {
		t.Fatalf("expected ErrRequired on Load outside UOW, got %v", err)
	}
	if err := h.Store(context.Background(), testManagedVO{n: 1}); !errors.Is(err, ErrRequired) {
		t.Fatalf("expected ErrRequired on Store outside UOW, got %v", err)
	}

	m, err := NewManagedRoutingManager(staticResolver{res: nestedResource{&testTx{}, func(context.Context, string) error { return nil }}}, defaults(), reg)
	if err != nil {
		t.Fatalf("NewManagedRoutingManager: %v", err)
	}
	if _, err := ValueResource(reg, "late", testManagedVO{n: 1}, func(_, b testManagedVO) (testManagedVO, error) { return b, nil }); !errors.Is(err, ErrRegistrySealed) {
		t.Fatalf("expected ErrRegistrySealed after seal, got %v", err)
	}

	ctx := testContext(t)
	err = m.Within(ctx, Options{Mode: ReadOnly}, func(c context.Context) error {
		v, err := h.Load(c)
		if err != nil || v.n != 10 {
			t.Fatalf("ReadOnly Load = %+v, %v", v, err)
		}
		if err := h.Store(c, testManagedVO{n: 2}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("expected ErrReadOnly on Store, got %v", err)
		}
		return nil
	})
	if !errors.Is(err, ErrRollbackOnly) || !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrRollbackOnly wrapping ErrReadOnly, got %v", err)
	}

	err = m.Within(ctx, Options{Mode: ReadWrite}, func(c context.Context) error {
		v, err := h.Load(c)
		if err != nil || v.n != 10 {
			t.Fatalf("root Load = %+v, %v", v, err)
		}
		opt := Options{Propagation: Nested}

		// Child Load before Store returns Absent; grandchild stores with nil middle child (p == nil branch).
		if err := m.Within(c, opt, func(mid context.Context) error {
			if _, err := h.Load(mid); !errors.Is(err, Absent) {
				t.Fatalf("expected Absent in untouched child, got %v", err)
			}
			return m.Within(mid, opt, func(grand context.Context) error {
				return h.Store(grand, testManagedVO{n: 5})
			})
		}); err != nil {
			t.Fatalf("nested p==nil merge failed: %v", err)
		}
		if v, err = h.Load(c); err != nil || v.n != 15 {
			t.Fatalf("expected root n=15 after commit, got %+v, %v", v, err)
		}

		// Merge error rolls back child and leaves parent untouched.
		if err := m.Within(c, opt, func(child context.Context) error {
			return h.Store(child, testManagedVO{n: 99})
		}); !errors.Is(err, ErrNestedRolledBack) || !errors.Is(err, mergeReject) {
			t.Fatalf("expected ErrNestedRolledBack/mergeReject, got %v", err)
		}

		// Merge returning invalid VO fails vo.Check(res) and rolls back child.
		if err := m.Within(c, opt, func(child context.Context) error {
			return h.Store(child, testManagedVO{n: 88})
		}); !errors.Is(err, ErrNestedRolledBack) {
			t.Fatalf("expected ErrNestedRolledBack for invalid merge result, got %v", err)
		}

		v, err = h.Load(c)
		if err != nil || v.n != 15 {
			t.Fatalf("expected parent preserved at n=15, got %+v, %v", v, err)
		}
		return RollbackStatus(c)
	})
	if err != nil {
		t.Fatalf("ReadWrite Within: %v", err)
	}
}

func TestManagedEdgeCasesAndErrors(t *testing.T) {
	if _, err := NewManagedManager(nil, defaults(), nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil registry, got %v", err)
	}
	if _, err := NewManagedManager(nil, defaults(), NewRegistry()); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil base, got %v", err)
	}
	if _, err := NewManagedRoutingManager(nil, defaults(), nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil registry, got %v", err)
	}
	if _, err := NewManagedRoutingManager(nil, defaults(), NewRegistry()); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil resolver, got %v", err)
	}

	combineInt := func(a, b int) (int, error) { return a + b, nil }
	if _, err := Register(nil, "a", 0, combineInt); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("nil registry: %v", err)
	}
	if _, err := Register(NewRegistry(), "  ", 0, combineInt); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("empty name: %v", err)
	}
	if _, err := Register[int](NewRegistry(), "a", 0, nil); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("nil combine: %v", err)
	}
	if _, err := Register(&Registry{}, "a", 0, combineInt); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("zero Registry names==nil: %v", err)
	}
	if _, err := Register(NewRegistry(), "chan", make(chan int), func(a, b chan int) (chan int, error) { return b, nil }); !errors.Is(err, ErrSnapshot) {
		t.Fatalf("uncopyable initial: %v", err)
	}

	var nilManaged *Managed[int]
	if _, err := nilManaged.Load(testContext(t)); !errors.Is(err, ErrOptionsInvalid) {
		t.Fatalf("nil Managed Load: %v", err)
	}

	otherReg := NewRegistry()
	unreg, err := Register(otherReg, "other", 1, combineInt)
	if err != nil {
		t.Fatal(err)
	}
	uncopyable, err := Register(otherReg, "any", any(1), func(_, b any) (any, error) { return b, nil })
	if err != nil {
		t.Fatal(err)
	}

	fifo := NewManagedFIFO[string](0, nil)
	if fifo.limitErr != ErrOptionsInvalid {
		t.Fatalf("expected default limitErr ErrOptionsInvalid, got %v", fifo.limitErr)
	}

	m, err := NewManagedManager(nestedResource{&testTx{}, func(context.Context, string) error { return nil }}, defaults(), NewRegistry())
	if err != nil {
		t.Fatal(err)
	}

	var escaped context.Context
	ctx := testContext(t)
	_ = m.Within(ctx, Options{Mode: ReadWrite}, func(c context.Context) error {
		escaped = c
		if _, err := unreg.Load(c); !errors.Is(err, ErrResourceMismatch) {
			t.Fatalf("unregistered Load: %v", err)
		}
		if err := uncopyable.Store(c, make(chan int)); !errors.Is(err, ErrSnapshot) {
			t.Fatalf("uncopyable Store: %v", err)
		}
		return nil
	})
	if _, err := unreg.Load(escaped); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed view Load: %v", err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite}, func(c context.Context) error {
		if err := unreg.Store(c, 5); !errors.Is(err, ErrResourceMismatch) {
			t.Fatalf("unregistered Store: %v", err)
		}
		return RollbackStatus(c)
	}); !errors.Is(err, ErrRollbackOnly) {
		t.Fatalf("expected rollback-only after unregistered Store, got %v", err)
	}
	if err := m.Within(ctx, Options{Mode: ReadWrite}, func(c context.Context) error {
		_ = fifo.Attach(c)
		return RollbackStatus(c)
	}); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy attaching FIFO outside bindingPhase, got %v", err)
	}

	if err := WithinHandler(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, ErrRequired) {
		t.Fatalf("WithinHandler outside UOW: %v", err)
	}
	if got := (&NestedRollbackError{ScopeID: "s1"}).Error(); !strings.Contains(got, "s1") {
		t.Fatalf("NestedRollbackError.Error = %q", got)
	}
	if got := (&LocalRollbackOnlyError{ScopeID: "s2"}).Error(); !strings.Contains(got, "s2") {
		t.Fatalf("LocalRollbackOnlyError.Error = %q", got)
	}
	if got := (&RootRollbackOnlyError{OperationID: "o1"}).Error(); !strings.Contains(got, "o1") {
		t.Fatalf("RootRollbackOnlyError.Error = %q", got)
	}
	if err := runDispose(panicParticipant{}); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("expected dispose panic recovery error, got %v", err)
	}
}
