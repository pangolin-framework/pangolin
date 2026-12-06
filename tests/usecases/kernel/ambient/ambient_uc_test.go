package ambient_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

func TestUC_AMB_01_CopyOnWriteNesting(t *testing.T) {
	v := ambient.New[string]()
	parent := context.Background()

	t.Run("happy-bind-child-leaves-parent-unchanged", func(t *testing.T) {
		if _, ok := v.Current(parent); ok {
			t.Fatal("expected parent context to have no binding")
		}
		if d := v.Depth(parent); d != 0 {
			t.Fatalf("expected parent depth 0, got %d", d)
		}

		child := v.With(parent, "outer-val")
		got, ok := v.Current(child)
		if !ok || got != "outer-val" {
			t.Fatalf("child Current = (%q, %v), want (outer-val, true)", got, ok)
		}
		if _, ok := v.Current(parent); ok {
			t.Fatal("parent context was mutated by child With")
		}

		// Nested override restores outer value after exit.
		var outerSeenInside string
		var outerOK bool
		if err := v.Scope(child, "inner-val", func(nested context.Context) error {
			inner, ok := v.Current(nested)
			if !ok || inner != "inner-val" {
				t.Fatalf("nested Current = (%q, %v), want (inner-val, true)", inner, ok)
			}
			if d := v.Depth(nested); d != 2 {
				t.Fatalf("nested Depth = %d, want 2", d)
			}
			outerSeenInside, outerOK = v.Outer(nested)
			return nil
		}); err != nil {
			t.Fatalf("Scope returned error: %v", err)
		}
		if !outerOK || outerSeenInside != "outer-val" {
			t.Fatalf("Outer inside Scope = (%q, %v), want (outer-val, true)", outerSeenInside, outerOK)
		}
		// After Scope exits, child still sees outer-val.
		after, ok := v.Current(child)
		if !ok || after != "outer-val" {
			t.Fatalf("after Scope child Current = (%q, %v), want (outer-val, true)", after, ok)
		}
	})

	t.Run("negative-clear-detaches-without-mutating-parent", func(t *testing.T) {
		bound := v.With(parent, "active")
		cleared := v.Clear(bound)
		if _, ok := v.Current(cleared); ok {
			t.Fatal("expected cleared context to have no value")
		}
		if d := v.Depth(cleared); d != 0 {
			t.Fatalf("expected cleared depth 0, got %d", d)
		}
		// Original bound context remains intact.
		still, ok := v.Current(bound)
		if !ok || still != "active" {
			t.Fatalf("bound Current = (%q, %v), want (active, true)", still, ok)
		}
	})

	t.Run("boundary-nil-parent-handled-safely", func(t *testing.T) {
		var nilCtx context.Context
		child := v.With(nilCtx, "from-nil")
		got, ok := v.Current(child)
		if !ok || got != "from-nil" {
			t.Fatalf("With(nil) Current = (%q, %v), want (from-nil, true)", got, ok)
		}
		if _, ok := v.Outer(child); ok {
			t.Fatal("expected no Outer at depth 1")
		}
	})
}

func TestUC_AMB_02_VarIsolationAndNoContextWithValueForgery(t *testing.T) {
	varA := ambient.New[string]()
	varB := ambient.New[string]()

	t.Run("happy-same-type-vars-isolated", func(t *testing.T) {
		ctx := varA.With(context.Background(), "alpha")
		if got, ok := varA.Current(ctx); !ok || got != "alpha" {
			t.Fatalf("varA Current = (%q, %v), want (alpha, true)", got, ok)
		}
		if got, ok := varB.Current(ctx); ok {
			t.Fatalf("varB unexpectedly read varA value %q", got)
		}

		ctxBoth := varB.With(ctx, "beta")
		if got, ok := varA.Current(ctxBoth); !ok || got != "alpha" {
			t.Fatalf("varA after varB.With = (%q, %v), want (alpha, true)", got, ok)
		}
		if got, ok := varB.Current(ctxBoth); !ok || got != "beta" {
			t.Fatalf("varB after varB.With = (%q, %v), want (beta, true)", got, ok)
		}
	})

	t.Run("negative-forged-context-with-value-unreadable", func(t *testing.T) {
		type stringKey string
		forged := context.WithValue(context.Background(), stringKey("ambient"), "forged-secret")
		forged = context.WithValue(forged, "ambient", "forged-secret")
		forged = context.WithValue(forged, varA, "forged-var")

		if got, ok := varA.Current(forged); ok {
			t.Fatalf("varA read forged context.WithValue value %q", got)
		}
		if got, ok := varB.Current(forged); ok {
			t.Fatalf("varB read forged context.WithValue value %q", got)
		}
	})

	t.Run("boundary-zero-value-var-reads-absent", func(t *testing.T) {
		var zero ambient.Var[string]
		ctx := varA.With(context.Background(), "alpha")
		if _, ok := zero.Current(ctx); ok {
			t.Fatal("zero Var unexpectedly returned a value")
		}
		if zero.Depth(ctx) != 0 {
			t.Fatalf("zero Var Depth = %d, want 0", zero.Depth(ctx))
		}
	})
}
