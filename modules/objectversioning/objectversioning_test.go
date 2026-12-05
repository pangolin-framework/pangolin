package objectversioning_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func openStore(t *testing.T) (*ovdb.Store, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800004, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	st, err := ovdb.NewStore(res.Pool(), d)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	return st, func() { _ = res.Pool().Close() }
}

func TestCanonicalizeDiffAndReconciler(t *testing.T) {
	b := policy.NewDefinitionBuilder()
	if err := objectversioning.RegisterPermissions(b); err != nil {
		t.Fatal(err)
	}
	if err := objectversioning.RegisterPermissions(nil); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if objectversioning.ErrVersionConflict.Code() != "OBJECTVERSIONING_CONFLICT" || objectversioning.ErrVersionConflict.HTTPStatus() != 409 {
		t.Fatal("err meta")
	}

	rule := objectversioning.CollectionKey("items", "id")
	// Same logical content with reordered object keys and reordered keyed array items => identical canonical JSON & SHA-256!
	s1 := `{"b":2,"a":1,"items":[{"id":"2","qty":5},{"id":"1","qty":3}]}`
	s2 := `{"items":[{"qty":3,"id":"1"},{"qty":5,"id":"2"}],"a":1,"b":2}`
	c1, h1, err := objectversioning.Canonicalize(s1, rule)
	c2, h2, err2 := objectversioning.Canonicalize(json.RawMessage(s2), rule)
	if err != nil || err2 != nil || c1 != c2 || h1 != h2 {
		t.Fatalf("canonical mismatch: %q (%s) vs %q (%s)", c1, h1, c2, h2)
	}
	if _, _, err := objectversioning.Canonicalize(nil); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := objectversioning.Canonicalize("{bad"); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}

	// Key-aligned Diff + index-aligned array Diff.
	vA := `{"title":"Old","tags":["a","b"],"items":[{"id":"1","qty":3},{"id":"2","qty":5}]}`
	vB := `{"title":"New","extra":true,"tags":["a","c","d"],"items":[{"id":"2","qty":9},{"id":"3","qty":1}]}`
	ops, err := objectversioning.Diff(vA, vB, rule)
	if err != nil || len(ops) < 5 {
		t.Fatalf("Diff ops: %+v %v", ops, err)
	}
	if _, err := objectversioning.Diff("{bad", vB); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := objectversioning.Diff(vA, "{bad"); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}

	// Generic Reconciler[T, K] with Add, Update, Remove, and ReviveSoftDeleted.
	type line struct {
		ID      string
		Qty     int
		Deleted bool
	}
	current := []line{
		{ID: "keep-same", Qty: 1},
		{ID: "update-me", Qty: 2},
		{ID: "remove-me", Qty: 3},
		{ID: "revive-me", Qty: 4, Deleted: true},
		{ID: "already-del", Qty: 5, Deleted: true},
	}
	snapshot := []line{
		{ID: "keep-same", Qty: 1},
		{ID: "update-me", Qty: 20},
		{ID: "revive-me", Qty: 4},
		{ID: "add-me", Qty: 9},
	}
	plan := objectversioning.Reconcile(
		current, snapshot,
		func(l line) string { return l.ID },
		func(l line) bool { return l.Deleted },
		func(a, b line) bool { return a.Qty == b.Qty },
	)
	if len(plan.Add) != 1 || plan.Add[0].ID != "add-me" ||
		len(plan.Update) != 1 || plan.Update[0].Snapshot.Qty != 20 ||
		len(plan.Remove) != 1 || plan.Remove[0].ID != "remove-me" ||
		len(plan.ReviveSoftDeleted) != 1 || plan.ReviveSoftDeleted[0].Current.ID != "revive-me" {
		t.Fatalf("unexpected ReconcilePlan: %+v", plan)
	}
}

func TestServiceCommitPublishRestoreAsOfAndProtectedPrune(t *testing.T) {
	if _, err := objectversioning.NewService(nil); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	st, cleanup := openStore(t)
	defer cleanup()

	baseTime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	curTime := baseTime
	svc, err := objectversioning.NewService(st, objectversioning.WithClock(func() time.Time { return curTime }))
	if err != nil {
		t.Fatal(err)
	}
	ctx := scopedCtx(t, "t1")

	// Commit v1, deduplicate identical commit, then Publish v2 with EffectiveFrom.
	v1, created, err := svc.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: "form", ObjectID: "f1",
		State: map[string]any{"v": 1, "name": "Draft"},
		Note:  "initial",
	})
	if err != nil || !created || v1.Number != 1 {
		t.Fatalf("v1: %+v %v %v", v1, created, err)
	}
	v1Dup, created2, err := svc.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: "form", ObjectID: "f1",
		State: map[string]any{"name": "Draft", "v": 1},
	})
	if err != nil || created2 || v1Dup.ID != v1.ID {
		t.Fatalf("dedup failed: %+v %v %v", v1Dup, created2, err)
	}

	eff1 := baseTime.Add(24 * time.Hour)
	curTime = baseTime.Add(24 * time.Hour)
	v2, err := svc.Publish(ctx, objectversioning.PublishRequest{
		ObjectType: "form", ObjectID: "f1",
		State: map[string]any{"v": 2, "name": "Published"},
		EffectiveFrom: &eff1,
	})
	if err != nil || v2.Number != 2 {
		t.Fatalf("v2 publish: %+v %v", v2, err)
	}
	pub, err := svc.GetByLabel(ctx, "form", "f1", "published")
	if err != nil || pub.ID != v2.ID {
		t.Fatalf("GetByLabel: %+v %v", pub, err)
	}

	// Commit v3 (pinned), v4 (old prunable), v5 (old prunable same day), v6 (latest).
	curTime = baseTime.Add(48 * time.Hour)
	v3, _, _ := svc.Commit(ctx, objectversioning.CommitRequest{ObjectType: "form", ObjectID: "f1", State: map[string]any{"v": 3}})
	if err := svc.Pin(ctx, v3.ID, "case-100"); err != nil {
		t.Fatal(err)
	}
	curTime = baseTime.Add(72 * time.Hour)
	v4, _, _ := svc.Commit(ctx, objectversioning.CommitRequest{ObjectType: "form", ObjectID: "f1", State: map[string]any{"v": 4}})
	curTime = baseTime.Add(73 * time.Hour)
	v5, _, _ := svc.Commit(ctx, objectversioning.CommitRequest{ObjectType: "form", ObjectID: "f1", State: map[string]any{"v": 5}})

	// Restore to v1 with unsaved CurrentState -> creates safety snapshot v6 + restored v7 (RestoredFromVersionID == v1.ID)!
	curTime = baseTime.Add(10 * 24 * time.Hour)
	vRestored, err := svc.Restore(ctx, objectversioning.RestoreRequest{
		ObjectType:      "form",
		ObjectID:        "f1",
		TargetVersionID: v1.ID,
		CurrentState:    map[string]any{"v": 99, "unsaved": true},
		Note:            "rollback to v1",
	})
	if err != nil || vRestored.Number != 7 || vRestored.RestoredFromVersionID != v1.ID || vRestored.Content != v1.Content {
		t.Fatalf("Restore: %+v %v", vRestored, err)
	}

	// DiffVersions & As-Of.
	ops, err := svc.DiffVersions(ctx, v1.ID, v2.ID)
	if err != nil || len(ops) == 0 {
		t.Fatalf("DiffVersions: %+v %v", ops, err)
	}
	asOf, err := svc.GetAsOf(ctx, "form", "f1", eff1.Add(time.Hour))
	if err != nil || asOf.ID != v2.ID {
		t.Fatalf("GetAsOf: %+v %v", asOf, err)
	}
	if _, err := svc.GetAsOf(ctx, "form", "f1", baseTime); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatalf("expected ErrNotFound before eff1, got %v", err)
	}

	// Prune with KeepAll -> prunes 0.
	repAll, err := svc.Prune(ctx, "form", "f1", objectversioning.KeepAll(), nil)
	if err != nil || repAll.Pruned != 0 {
		t.Fatalf("KeepAll: %+v %v", repAll, err)
	}

	// Prune with failing OnPruned hook -> preserves rows and counts Failed!
	repFail, err := svc.Prune(ctx, "form", "f1", objectversioning.KeepLast(1), func(context.Context, objectversioning.Version) error {
		return errors.New("hook-boom")
	})
	if err != nil || repFail.Pruned != 0 || repFail.Failed == 0 {
		t.Fatalf("hook fail prune: %+v %v", repFail, err)
	}

	// Prune with Tiered(keepAllFor=24h, keepDailyFor=7d):
	// Mandatory exemptions protect: latest (v7), labeled+effectiveFrom (v2), pinned (v3).
	// v6 is within 24h (kept); v5 is newest of day 4 within 7d (kept); v4 & v1 are pruned!
	var prunedIDs []string
	repTiered, err := svc.Prune(ctx, "form", "f1", objectversioning.Tiered(24*time.Hour, 7*24*time.Hour), func(_ context.Context, v objectversioning.Version) error {
		prunedIDs = append(prunedIDs, v.ID)
		return nil
	})
	if err != nil || repTiered.Pruned != 2 {
		t.Fatalf("Tiered prune expected 2 pruned (v4, v1), got %+v %v (pruned=%v, v4=%s v5=%s)", repTiered, err, prunedIDs, v4.ID, v5.ID)
	}

	// Unpin v3 then KeepLast(1) prunes v3, v5, v6; leaves v7 (latest) and v2 (labeled + EffectiveFrom).
	if err := svc.Unpin(ctx, v3.ID, "case-100"); err != nil {
		t.Fatal(err)
	}
	repLast, err := svc.Prune(ctx, "form", "f1", objectversioning.KeepLast(1), nil)
	if err != nil || repLast.Pruned != 3 {
		t.Fatalf("KeepLast(1) expected 3 pruned, got %+v %v", repLast, err)
	}
	remaining, err := svc.List(ctx, "form", "f1")
	if err != nil || len(remaining) != 2 {
		t.Fatalf("expected 2 remaining protected versions (v7, v2), got %d %v", len(remaining), err)
	}

	// Validation & error paths.
	if _, _, err := svc.Commit(context.Background(), objectversioning.CommitRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.Commit(nil, objectversioning.CommitRequest{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.Commit(ctx, objectversioning.CommitRequest{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Restore(ctx, objectversioning.RestoreRequest{ObjectType: "form", ObjectID: "f1", TargetVersionID: "missing"}); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.List(ctx, "", ""); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.GetByID(ctx, ""); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.GetByID(ctx, "missing"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.SetLabel(ctx, "form", "f1", "l", "missing"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.GetByLabel(ctx, "form", "f1", "missing"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.Pin(ctx, "missing", "h1"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.Pin(ctx, "", ""); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.Unpin(ctx, "", ""); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.GetAsOf(ctx, "form", "f1", time.Time{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Prune(ctx, "", "", objectversioning.KeepAll(), nil); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	// Additional canonical/diff edge cases: non-object elements in keyed slice, bytes/struct inputs, pointer escaping, unscoped paths.
	_, _, _ = objectversioning.Canonicalize([]byte(`{"a/b~c":[1,2,3],"k":[{"id":1},{"id":2}]}`), objectversioning.CollectionKey("/k", "id"))
	_, _ = objectversioning.Diff(`{"k":[1,2]}`, `{"k":[1,3]}`, objectversioning.CollectionKey("/k", "id"))
	_, _ = objectversioning.Diff(`{"a":[1,2,3]}`, `{"a":[1]}`)
	_, _ = objectversioning.Diff(`{"a":1,"b":2}`, `{"a":1}`)
	if _, err := svc.Restore(context.Background(), objectversioning.RestoreRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Restore(ctx, objectversioning.RestoreRequest{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.List(context.Background(), "a", "b"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetByID(context.Background(), "v1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.DiffVersions(ctx, "missing", "v2"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.DiffVersions(ctx, v2.ID, "missing"); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.SetLabel(context.Background(), "a", "b", "c", "d"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.SetLabel(ctx, "", "", "", ""); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.GetByLabel(context.Background(), "a", "b", "c"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.Pin(context.Background(), "v", "h"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.Unpin(context.Background(), "v", "h"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetAsOf(context.Background(), "a", "b", baseTime); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Prune(context.Background(), "a", "b", objectversioning.KeepAll(), nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
}
