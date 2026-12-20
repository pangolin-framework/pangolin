package uow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/savepoint"
)

type nestedResource struct {
	*testTx
	exec func(context.Context, string) error
}

func (r nestedResource) Begin(c context.Context, _ EffectiveOptions) (context.Context, Transaction, error) {
	c = savepoint.With(c, savepoint.Control{Execute: r.exec, Duplicate: func(error) bool { return false }})
	return c, r.testTx, nil
}
func TestNestedAdmissionAndControlFailure(t *testing.T) {
	ctx := testContext(t)
	opt := Options{Propagation: Nested}
	writes := Options{Mode: ReadWrite}
	reject := func(context.Context) error { t.Fatal("callback should be rejected"); return nil }
	tx := &testTx{}
	m, _ := NewManager(testResource{tx: tx}, defaults())
	if e := m.Within(ctx, opt, reject); !errors.Is(e, ErrRequired) {
		t.Fatal(e)
	}
	if e := m.Within(ctx, writes, func(c context.Context) error { return m.Within(c, opt, reject) }); !errors.Is(e, ErrNestedUnsupported) {
		t.Fatal(e)
	}
	cause := errors.New("lost control")
	for _, step := range []string{"SAVEPOINT", "ROLLBACK TO", "RELEASE"} {
		t.Run(step, func(t *testing.T) {
			r := nestedResource{&testTx{}, func(c context.Context, q string) error {
				if strings.HasPrefix(q, step) {
					if step == "SAVEPOINT" {
						return ForceRootRollback(c, cause)
					}
					return cause
				}
				return nil
			}}
			m, _ := NewManager(r, defaults())
			err := m.Within(ctx, writes, func(c context.Context) error {
				e := m.Within(c, opt, func(context.Context) error {
					if step == "SAVEPOINT" {
						t.Fatal("late callback")
					}
					return errors.New("reject")
				})
				if !errors.Is(e, ErrRollbackOnly) || !errors.Is(e, cause) {
					t.Fatal(e)
				}
				return nil
			})
			var f Error
			if !errors.As(err, &f) || r.commits != 0 || r.rollbacks != 1 {
				t.Fatal(err)
			}
			if (step != "SAVEPOINT") != (f.Outcome() == Unknown) {
				t.Fatal(f.Outcome())
			}
		})
	}
}
func TestManagedStaging(t *testing.T) {
	registry := NewRegistry()
	seed := []int{1}
	a, e := Register(registry, "list", seed, func(p, x []int) ([]int, error) { return append(p, x...), nil })
	if e != nil {
		t.Fatal(e)
	}
	seed[0] = 99
	reject := errors.New("cannot merge")
	b, e := Register(registry, "counter", 1, func(p, x int) (int, error) {
		if x < 0 {
			return p, reject
		}
		return x, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	d := defaults()
	d.MaxNestedCount = 3
	m, e := NewManagedManager(nestedResource{&testTx{}, func(context.Context, string) error { return nil }}, d, registry)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := Register(registry, "other", 1, func(a, b int) (int, error) { return a + b, nil }); !errors.Is(e, ErrRegistrySealed) {
		t.Fatal(e)
	}
	err := m.Within(testContext(t), Options{Mode: ReadWrite}, func(c context.Context) error {
		opt := Options{Propagation: Nested}
		e := m.Within(c, opt, func(x context.Context) error {
			if err := a.Store(x, []int{2}); err != nil {
				return err
			}
			return b.Store(x, -1)
		})
		if !errors.Is(e, ErrNestedRolledBack) || !errors.Is(e, reject) {
			t.Fatal(e)
		}
		v, e := a.Load(c)
		if e != nil || len(v) != 1 || v[0] != 1 {
			t.Fatal(v, e)
		}
		v[0] = 42
		if e = m.Within(c, opt, func(x context.Context) error {
			return m.Within(x, opt, func(y context.Context) error {
				values := []int{3}
				if e := a.Store(y, values); e != nil {
					return e
				}
				values[0] = 44
				return b.Store(y, 0)
			})
		}); e != nil {
			return e
		}
		v, e = a.Load(c)
		if e != nil || len(v) != 2 || v[0] != 1 || v[1] != 3 {
			t.Fatal(v, e)
		}
		if n, e := b.Load(c); e != nil || n != 0 {
			t.Fatal(n, e)
		}
		if e = m.Within(c, opt, func(context.Context) error { return nil }); !errors.Is(e, ErrDepthExceeded) {
			t.Fatal(e)
		}
		return RollbackStatus(c)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPendingBranchFlush(t *testing.T) {
	registry := NewRegistry()
	var writes string
	queue, err := RegisterPending(registry, "repo", func(c context.Context, x string) error { writes += x; return nil })
	if err != nil {
		t.Fatal(err)
	}
	m, e := NewManagedManager(nestedResource{&testTx{}, func(context.Context, string) error { return nil }}, defaults(), registry)
	if e != nil {
		t.Fatal(e)
	}
	err = m.Within(testContext(t), Options{Mode: ReadWrite}, func(c context.Context) error {
		if e := queue.Append(c, "p"); e != nil {
			return e
		}
		return m.Within(c, Options{Propagation: Nested}, func(x context.Context) error {
			if e := queue.Append(x, "a"); e != nil {
				return e
			}
			sc, _ := Current(x)
			if e := sc.SaveChanges(x); e != nil {
				return e
			}
			if writes != "a" {
				t.Fatal(writes)
			}
			return queue.Append(x, "b")
		})
	})
	if err != nil || writes != "apb" {
		t.Fatal(err, writes)
	}
}
