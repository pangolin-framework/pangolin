package objectversioning_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubOrgProvider struct{}

func (stubOrgProvider) Kinds() []string { return []string{"org.organization"} }
func (stubOrgProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubOrgProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func orgScopedCtx(t *testing.T, tenantID, orgID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	}, stubOrgProvider{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "org.organization", ID: orgID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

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
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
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
	svc, err := objectversioning.NewService(st, objectversioning.WithClock(clock.Func(func() time.Time { return curTime })))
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
		State:         map[string]any{"v": 2, "name": "Published"},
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

	// Prune with failing OnPruned hook on separate object -> counts Failed after guarded delete!
	_, _, _ = svc.Commit(ctx, objectversioning.CommitRequest{ObjectType: "form", ObjectID: "f-hook", State: map[string]any{"v": 1}})
	_, _, _ = svc.Commit(ctx, objectversioning.CommitRequest{ObjectType: "form", ObjectID: "f-hook", State: map[string]any{"v": 2}})
	repFail, err := svc.Prune(ctx, "form", "f-hook", objectversioning.KeepLast(1), func(context.Context, objectversioning.Version) error {
		return errors.New("hook-boom")
	})
	if err != nil || repFail.Pruned != 0 || repFail.Failed != 1 {
		t.Fatalf("hook fail prune: %+v %v", repFail, err)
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

func TestV051AuditRegressionsObjectVersioning(t *testing.T) {
	// OV-4a: Trailing JSON tokens rejected.
	for _, bad := range []string{`{"a":1}{"b":2}`, `{"a":1} trailing`, `{"a":1} null`, `123 456`} {
		if _, _, err := objectversioning.Canonicalize(bad); !errors.Is(err, objectversioning.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for trailing JSON %q, got %v", bad, err)
		}
	}

	// OV-4b: Number canonicalization (-0, 1.0, 1e0, 1e1, arbitrary precision, extreme exponents) & no spurious Diff.
	pairs := [][2]string{
		{`{"n":-0}`, `{"n":0}`},
		{`{"n":-0.00e+10}`, `{"n":0}`},
		{`{"n":1}`, `{"n":1.0}`},
		{`{"n":1}`, `{"n":1e0}`},
		{`{"n":10}`, `{"n":1e1}`},
		{`{"n":0.05}`, `{"n":5.00e-2}`},
		{`{"n":-12.3}`, `{"n":-1.2300e1}`},
		{`{"n":90071992547409931234567890}`, `{"n":90071992547409931234567890.0}`},
		{`{"n":1e2000}`, `{"n":10e1999}`},
		{`{"n":1.2e-2000}`, `{"n":0.12e-1999}`},
	}
	for _, p := range pairs {
		c1, h1, err1 := objectversioning.Canonicalize(p[0])
		c2, h2, err2 := objectversioning.Canonicalize(p[1])
		if err1 != nil || err2 != nil || c1 != c2 || h1 != h2 {
			t.Fatalf("number canonical mismatch for %s vs %s: (%q,%s,%v) vs (%q,%s,%v)", p[0], p[1], c1, h1, err1, c2, h2, err2)
		}
		ops, err := objectversioning.Diff(p[0], p[1])
		if err != nil || len(ops) != 0 {
			t.Fatalf("expected 0 diff ops for %s vs %s, got %+v %v", p[0], p[1], ops, err)
		}
	}

	// OV-4c: Type-tagged keyString (1 vs "1", true vs "true", null vs "null") never collide,
	// duplicate keys fall back cleanly to index-aligned diff, strict weak order across permutations.
	ruleItems := objectversioning.CollectionKey("/items", "id")
	typedA := `{"items":[{"id":1,"v":"num"},{"id":"1","v":"str"},{"id":true,"v":"bool"},{"id":"true","v":"bstr"},{"id":null,"v":"nil"},{"id":false,"v":"f"}]}`
	typedB := `{"items":[{"id":"1","v":"str-mod"},{"id":1,"v":"num"},{"id":true,"v":"bool"},{"id":"true","v":"bstr"},{"id":null,"v":"nil"},{"id":false,"v":"f"}]}`
	opsTyped, err := objectversioning.Diff(typedA, typedB, ruleItems)
	if err != nil || len(opsTyped) != 1 || opsTyped[0].Op != "replace" || !strings.Contains(opsTyped[0].Path, "s:1") {
		t.Fatalf("expected 1 typed-key diff op on s:1, got %+v %v", opsTyped, err)
	}

	// Duplicate keys in diffKeyedSlice -> fall back to index-aligned diff (must not drop items).
	dupA := `{"items":[{"id":"x","v":1},{"id":"x","v":2}]}`
	dupB := `{"items":[{"id":"x","v":1},{"id":"x","v":3}]}`
	opsDup, err := objectversioning.Diff(dupA, dupB, ruleItems)
	if err != nil || len(opsDup) != 1 || opsDup[0].Path != "/items/1/v" {
		t.Fatalf("expected index-aligned fallback on duplicate keys, got %+v %v", opsDup, err)
	}

	// Strict weak order: mixed maps with key, maps without key, and primitives across permutations.
	perm1 := `{"items":[{"id":"2"}, "prim-b", {"no_id":1}, {"id":"1"}, 42, {"id":"1","extra":true}]}`
	perm2 := `{"items":[42, {"id":"1","extra":true}, {"no_id":1}, {"id":"2"}, {"id":"1"}, "prim-b"]}`
	cp1, hp1, err := objectversioning.Canonicalize(perm1, ruleItems)
	cp2, hp2, err2 := objectversioning.Canonicalize(perm2, ruleItems)
	if err != nil || err2 != nil || cp1 != cp2 || hp1 != hp2 {
		t.Fatalf("strict weak order failed: %s vs %s (%v/%v)", cp1, cp2, err, err2)
	}

	// OV-4d: Nested wildcard CollectionKey + escaping '/' and ']' in DiffOp.Path.
	wildRules := []objectversioning.CollectionKeyRule{
		objectversioning.CollectionKey("/orders", "id"),
		objectversioning.CollectionKey("/orders/*/items", "sku"),
	}
	wA := `{"orders":[{"id":"o/1]a","items":[{"sku":"b/2]","q":2},{"sku":"a","q":1}]}]}`
	wB := `{"orders":[{"id":"o/1]a","items":[{"sku":"a","q":1},{"sku":"b/2]","q":2}]}]}`
	cwA, hwA, err := objectversioning.Canonicalize(wA, wildRules...)
	cwB, hwB, err2 := objectversioning.Canonicalize(wB, wildRules...)
	if err != nil || err2 != nil || cwA != cwB || hwA != hwB {
		t.Fatalf("nested wildcard canonicalize failed: %s vs %s (%v/%v)", cwA, cwB, err, err2)
	}
	wC := `{"orders":[{"id":"o/1]a","items":[{"sku":"a","q":1},{"sku":"b/2]","q":9}]}]}`
	opsWild, err := objectversioning.Diff(wA, wC, wildRules...)
	if err != nil || len(opsWild) != 1 {
		t.Fatalf("nested wildcard diff failed: %+v %v", opsWild, err)
	}
	wantPath := "/orders[id=s:o~11~2a]/items[sku=s:b~12~2]/q"
	if opsWild[0].Path != wantPath {
		t.Fatalf("expected escaped wildcard path %q, got %q", wantPath, opsWild[0].Path)
	}

	// OV-6: Reconcile never overwrites active row with soft-deleted row & deduplicates snapshot keys.
	type child struct {
		Key     string
		Val     int
		Deleted bool
	}
	recPlan := objectversioning.Reconcile(
		[]child{
			{Key: "k1", Val: 1, Deleted: false},
			{Key: "k1", Val: 99, Deleted: true}, // historical soft-deleted row with same key
			{Key: "k2", Val: 2, Deleted: true},
			{Key: "k2", Val: 2, Deleted: false},
		},
		[]child{
			{Key: "k1", Val: 10},
			{Key: "k1", Val: 20}, // duplicate snapshot key
			{Key: "k2", Val: 2},
			{Key: "k3", Val: 3},
			{Key: "k3", Val: 4}, // duplicate snapshot key
		},
		func(c child) string { return c.Key },
		func(c child) bool { return c.Deleted },
		func(a, b child) bool { return a.Val == b.Val },
	)
	if len(recPlan.ReviveSoftDeleted) != 0 || len(recPlan.Update) != 1 || recPlan.Update[0].Snapshot.Val != 10 || len(recPlan.Add) != 1 || recPlan.Add[0].Val != 3 {
		t.Fatalf("OV-6 Reconcile failed: %+v", recPlan)
	}

	// OV-1, OV-3, OV-5 on real SQLite store with v0.5.1 migration.
	st, cleanup := openStore(t)
	defer cleanup()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	svc, _ := objectversioning.NewService(st, objectversioning.WithClock(clock.Func(func() time.Time { return now })))

	// OV-1: Two scopes in the same tenant with identical (object_type, object_id) are strictly isolated!
	org1Ctx := orgScopedCtx(t, "t1", "org-1")
	org2Ctx := orgScopedCtx(t, "t1", "org-2")
	o1v1, _, err := svc.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "shared-id", State: map[string]any{"org": 1}})
	if err != nil || o1v1.Number != 1 {
		t.Fatalf("org1 commit: %+v %v", o1v1, err)
	}
	o2v1, _, err := svc.Commit(org2Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "shared-id", State: map[string]any{"org": 2}})
	if err != nil || o2v1.Number != 1 {
		t.Fatalf("org2 commit should start at number 1 independently: %+v %v", o2v1, err)
	}
	if err := svc.SetLabel(org1Ctx, "doc", "shared-id", "published", o1v1.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetLabel(org2Ctx, "doc", "shared-id", "published", o2v1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetByID(org1Ctx, o2v1.ID); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatalf("org1 must not read org2 version: %v", err)
	}
	if got, err := svc.GetByLabel(org1Ctx, "doc", "shared-id", "published"); err != nil || got.ID != o1v1.ID {
		t.Fatalf("org1 label isolated: %+v %v", got, err)
	}

	// OV-3: DiffVersions across different objects fails with ErrNotFound!
	d1v1, _, _ := svc.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "d1", State: map[string]any{"a": 1}})
	d2v1, _, _ := svc.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "d2", State: map[string]any{"a": 2}})
	if _, err := svc.DiffVersions(org1Ctx, d1v1.ID, d2v1.ID); !errors.Is(err, objectversioning.ErrNotFound) {
		t.Fatalf("expected ErrNotFound diffing across objects, got %v", err)
	}

	// OV-5: Invalid retention policies rejected; Tiered overflow avoided; TOCTOU protection prevents onPruned on concurrently protected row!
	for _, badPol := range []objectversioning.RetentionPolicy{
		{Kind: objectversioning.RetentionKind(99)},
		objectversioning.KeepLast(-1),
		objectversioning.Tiered(-time.Hour, time.Hour),
		objectversioning.Tiered(time.Hour, -time.Hour),
	} {
		if _, err := svc.Prune(org1Ctx, "doc", "d1", badPol, nil); !errors.Is(err, objectversioning.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for policy %+v, got %v", badPol, err)
		}
	}

	// Tiered duration overflow: KeepAllFor + KeepDailyFor would overflow int64 if added directly!
	curTime := now.Add(-48 * time.Hour)
	svcTime, _ := objectversioning.NewService(st, objectversioning.WithClock(clock.Func(func() time.Time { return curTime })))
	_, _, _ = svcTime.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "ovf", State: map[string]any{"v": 1}})
	curTime = now
	_, _, _ = svcTime.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "ovf", State: map[string]any{"v": 2}})
	repOvf, err := svcTime.Prune(org1Ctx, "doc", "ovf", objectversioning.Tiered(time.Hour, math.MaxInt64), nil)
	if err != nil || repOvf.Pruned != 0 || repOvf.Protected != 2 {
		t.Fatalf("Tiered overflow pruned version that should be kept: %+v %v", repOvf, err)
	}

	// TOCTOU race: concurrent Pin happens AFTER ListPinnedVersionIDs and BEFORE DeleteVersion ->
	// guarded DeleteVersion returns (false, nil) and onPruned MUST NOT run!
	r1, _, _ := svcTime.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "race", State: map[string]any{"v": 1}})
	_, _, _ = svcTime.Commit(org1Ctx, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "race", State: map[string]any{"v": 2}})
	racerStore := &pinBeforeDeleteStore{Store: st, targetID: r1.ID}
	racerSvc, _ := objectversioning.NewService(racerStore, objectversioning.WithClock(clock.Func(func() time.Time { return now })))
	hookCalled := false
	repRace, err := racerSvc.Prune(org1Ctx, "doc", "race", objectversioning.KeepLast(1), func(context.Context, objectversioning.Version) error {
		hookCalled = true
		return nil
	})
	if err != nil || repRace.Pruned != 0 || repRace.Protected != 2 || hookCalled {
		t.Fatalf("TOCTOU pin failed to protect version/blob: rep=%+v hookCalled=%v err=%v", repRace, hookCalled, err)
	}
}

type pinBeforeDeleteStore struct {
	objectversioning.Store
	targetID string
}

func (s *pinBeforeDeleteStore) DeleteVersion(ctx context.Context, owner scope.ScopeRef, versionID string) (bool, error) {
	if versionID == s.targetID {
		_ = s.Store.InsertPin(ctx, objectversioning.Pin{
			TenantID: owner.TenantID, ScopeKind: owner.Kind, ScopeID: owner.ID,
			VersionID: versionID, Holder: "concurrent-pin", CreatedAt: time.Now().UTC(),
		})
	}
	return s.Store.DeleteVersion(ctx, owner, versionID)
}
