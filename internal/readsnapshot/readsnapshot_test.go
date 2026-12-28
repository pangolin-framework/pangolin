package readsnapshot_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/readsnapshot"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func openTestDB(t *testing.T, maxOpen int) *sqlite.Resource {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "snap.db"), MaxOpen: maxOpen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	return res
}

func TestWithLookupGuardsAndNesting(t *testing.T) {
	res1 := openTestDB(t, 2)
	res2 := openTestDB(t, 1)
	db1, db2 := res1.Pool(), res2.Pool()

	tx1, err := db1.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx1.Rollback() }()

	tx2, err := db2.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback() }()

	// Nil and empty inputs fail closed / no-op.
	if got, ok := readsnapshot.Lookup(nil, db1, "t1"); ok || got != nil {
		t.Fatalf("nil ctx lookup = (%v, %v)", got, ok)
	}
	if got, ok := readsnapshot.Lookup(t.Context(), nil, "t1"); ok || got != nil {
		t.Fatalf("nil db lookup = (%v, %v)", got, ok)
	}
	if got, ok := readsnapshot.Lookup(t.Context(), db1, ""); ok || got != nil {
		t.Fatalf("empty tenant lookup = (%v, %v)", got, ok)
	}
	if got, ok := readsnapshot.Lookup(t.Context(), db1, "t1"); ok || got != nil {
		t.Fatalf("empty chain lookup = (%v, %v)", got, ok)
	}

	nilCtx, noop := readsnapshot.With(nil, nil, "t1", tx1)
	noop()
	if nilCtx == nil {
		t.Fatal("expected non-nil derived context for nil parent")
	}
	_, noop2 := readsnapshot.With(t.Context(), db1, "", tx1)
	noop2()
	_, noop3 := readsnapshot.With(t.Context(), db1, "t1", nil)
	noop3()

	// Single and nested multi-DB chain: db1 -> db2 -> lookup db1 & db2.
	ctx1, end1 := readsnapshot.With(t.Context(), db1, "t1", tx1)
	ctx1 = uow.AttachSlot(ctx1, readsnapshot.Slot())
	ctx2, end2 := readsnapshot.With(ctx1, db2, "t1", tx2)

	if got, ok := readsnapshot.Lookup(ctx2, db1, "t1"); !ok || got != tx1 {
		t.Fatalf("nested lookup db1 = (%v, %v), want tx1", got, ok)
	}
	if got, ok := readsnapshot.Lookup(ctx2, db2, "t1"); !ok || got != tx2 {
		t.Fatalf("nested lookup db2 = (%v, %v), want tx2", got, ok)
	}
	// Different tenant must never match.
	if got, ok := readsnapshot.Lookup(ctx2, db1, "t2"); ok || got != nil {
		t.Fatalf("cross-tenant lookup = (%v, %v), want miss", got, ok)
	}

	// uow.Detach clears the slot without mutating parent contexts.
	detached := uow.Detach(ctx2)
	if got, ok := readsnapshot.Lookup(detached, db1, "t1"); ok || got != nil {
		t.Fatalf("detached lookup db1 = (%v, %v), want miss", got, ok)
	}
	if got, ok := readsnapshot.Lookup(ctx2, db1, "t1"); !ok || got != tx1 {
		t.Fatalf("parent ctx2 mutated by Detach: (%v, %v)", got, ok)
	}

	// Concurrent reads across goroutines under -race.
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if got, ok := readsnapshot.Lookup(ctx2, db1, "t1"); !ok || got != tx1 {
				t.Errorf("concurrent lookup db1 = (%v, %v)", got, ok)
			}
			if got, ok := readsnapshot.Lookup(ctx2, db2, "t1"); !ok || got != tx2 {
				t.Errorf("concurrent lookup db2 = (%v, %v)", got, ok)
			}
		})
	}
	wg.Wait()

	// Inner deactivation leaves outer active; outer deactivation clears all.
	end2()
	if got, ok := readsnapshot.Lookup(ctx2, db2, "t1"); ok || got != nil {
		t.Fatalf("deactivated inner lookup db2 = (%v, %v), want miss", got, ok)
	}
	if got, ok := readsnapshot.Lookup(ctx2, db1, "t1"); !ok || got != tx1 {
		t.Fatalf("outer lookup db1 after inner end = (%v, %v), want tx1", got, ok)
	}

	// Re-pushing same (db1, t1) inner shadows outer while active, then falls back after end.
	tx1b, err := db1.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx1b.Rollback() }()
	ctxShadow, endShadow := readsnapshot.With(ctx1, db1, "t1", tx1b)
	if got, ok := readsnapshot.Lookup(ctxShadow, db1, "t1"); !ok || got != tx1b {
		t.Fatalf("shadow lookup = (%v, %v), want tx1b", got, ok)
	}
	endShadow()
	if got, ok := readsnapshot.Lookup(ctxShadow, db1, "t1"); !ok || got != tx1 {
		t.Fatalf("fallback lookup after shadow end = (%v, %v), want tx1", got, ok)
	}

	end1()
	if got, ok := readsnapshot.Lookup(ctx1, db1, "t1"); ok || got != nil {
		t.Fatalf("deactivated outer lookup db1 = (%v, %v), want miss", got, ok)
	}
}
