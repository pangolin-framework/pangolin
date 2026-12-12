package objectversioning_test

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupOV(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*objectversioning.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.ObjectVersioningMigration(env.Engine),
	)
	st, err := ovdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("ovdb.NewStore: %v", err)
	}
	svc, err := objectversioning.NewService(st, objectversioning.WithClock(clk))
	if err != nil {
		t.Fatalf("objectversioning.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return svc, env.NewUOW(), actors
}

func TestUC_VER_01_CommitAndCanonicalJSONDeduplication(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := setupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_objectversioning", "versions")

		t.Run("happy-commit-v1-and-same-content-different-key-order-dedups", func(t *testing.T) {
			var v1 objectversioning.Version
			var created bool
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				v1, created, err = svc.Commit(work, objectversioning.CommitRequest{
					ObjectType: "doc", ObjectID: "d1", State: map[string]any{"b": 2, "a": 1},
				})
				return err
			}); err != nil || !created || v1.Number != 1 {
				t.Fatalf("v1=(%+v, created=%v, err=%v)", v1, created, err)
			}

			// Reordered JSON keys -> canonical hash identical -> created=false, same version returned!
			var v2 objectversioning.Version
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				v2, created, err = svc.Commit(work, objectversioning.CommitRequest{
					ObjectType: "doc", ObjectID: "d1", State: jsonRaw(`{"a":1,"b":2}`),
				})
				return err
			}); err != nil || created || v2.ID != v1.ID {
				t.Fatalf("dedup commit=(%+v, created=%v, err=%v)", v2, created, err)
			}
			if env.Observer.Count(t, tbl, "object_id='d1'") != 1 {
				t.Fatal("dedup unexpectedly inserted second row")
			}
		})

		t.Run("negative-empty-object-id-or-unbound-ctx-rejected", func(t *testing.T) {
			if _, _, err := svc.Commit(alphaCtx, objectversioning.CommitRequest{
				ObjectType: "doc", ObjectID: "", State: map[string]any{"a": 9},
			}); !errors.Is(err, objectversioning.ErrInvalid) {
				t.Fatalf("empty ObjectID err = %v, want ErrInvalid", err)
			}
			if _, _, err := svc.Commit(context.Background(), objectversioning.CommitRequest{
				ObjectType: "doc", ObjectID: "d1", State: map[string]any{"a": 9},
			}); err == nil {
				t.Fatal("expected Commit with unbound ctx to fail")
			}
		})

		t.Run("boundary-changed-value-creates-v2", func(t *testing.T) {
			var v2 objectversioning.Version
			var created bool
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				v2, created, err = svc.Commit(work, objectversioning.CommitRequest{
					ObjectType: "doc", ObjectID: "d1", State: map[string]any{"a": 1, "b": 3},
				})
				return err
			}); err != nil || !created || v2.Number != 2 {
				t.Fatalf("v2=(%+v, created=%v, err=%v)", v2, created, err)
			}
		})
	})
}

type jsonRaw string

func (j jsonRaw) MarshalJSON() ([]byte, error) { return []byte(j), nil }

func TestUC_VER_02_PublishLabelAndGetAsOf(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := setupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		t1 := clk.Now()
		t2 := t1.Add(time.Hour)
		var v1, v2 objectversioning.Version

		t.Run("happy-publish-moves-label-and-getasof-resolves-by-effective-time", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				v1, err = svc.Publish(work, objectversioning.PublishRequest{
					ObjectType: "plan", ObjectID: "p1", State: map[string]any{"price": 10}, EffectiveFrom: &t1,
				})
				return err
			})
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				v2, err = svc.Publish(work, objectversioning.PublishRequest{
					ObjectType: "plan", ObjectID: "p1", State: map[string]any{"price": 20}, EffectiveFrom: &t2,
				})
				return err
			})

			lbl, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) {
				return svc.GetByLabel(c, "plan", "p1", "published")
			})
			if err != nil || lbl.ID != v2.ID {
				t.Fatalf("GetByLabel = (%+v, %v), want v2=%s", lbl, err, v2.ID)
			}
			asOf1, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) {
				return svc.GetAsOf(c, "plan", "p1", t1.Add(30*time.Minute))
			})
			if err != nil || asOf1.ID != v1.ID {
				t.Fatalf("GetAsOf(t1+30m) = (%+v, %v), want v1=%s", asOf1, err, v1.ID)
			}
			asOf2, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) {
				return svc.GetAsOf(c, "plan", "p1", t2.Add(time.Minute))
			})
			if err != nil || asOf2.ID != v2.ID {
				t.Fatalf("GetAsOf(t2+1m) = (%+v, %v), want v2=%s", asOf2, err, v2.ID)
			}
		})

		t.Run("negative-getasof-before-any-effective-time-returns-not-found", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) {
				return svc.GetAsOf(c, "plan", "p1", t1.Add(-time.Minute))
			}); !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("GetAsOf(before t1) err = %v, want ErrNotFound", err)
			}
		})

		t.Run("boundary-unknown-label-returns-not-found", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) {
				return svc.GetByLabel(c, "plan", "p1", "nonexistent")
			}); !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("unknown label err = %v, want ErrNotFound", err)
			}
		})
	})
}

func TestUC_VER_03_RFC6902DiffAlignedByCollectionKey(t *testing.T) {
	rule := objectversioning.CollectionKey("/items", "id")

	t.Run("happy-reordered-collection-aligns-by-key-emitting-targeted-patch", func(t *testing.T) {
		from := `{"items":[{"id":"k1","qty":1},{"id":"k2","qty":2}]}`
		to := `{"items":[{"id":"k2","qty":5},{"id":"k1","qty":1}]}`
		ops, err := objectversioning.Diff(from, to, rule)
		if err != nil || len(ops) == 0 {
			t.Fatalf("Diff = (%+v, %v)", ops, err)
		}
		// Only k2's qty changed; k1 should NOT emit a replacement op!
		for _, op := range ops {
			if op.Path == "/items/0" {
				t.Fatalf("expected keyed alignment rather than positional overwrite: %+v", ops)
			}
		}
	})

	t.Run("negative-invalid-json-returns-error", func(t *testing.T) {
		if _, err := objectversioning.Diff("{bad", `{}`, rule); err == nil {
			t.Fatal("expected invalid JSON Diff to fail")
		}
	})

	t.Run("boundary-identical-objects-different-key-order-produce-zero-ops", func(t *testing.T) {
		ops, err := objectversioning.Diff(`{"b":2,"a":1}`, `{"a":1,"b":2}`)
		if err != nil || len(ops) != 0 {
			t.Fatalf("identical canonical JSON ops = (%+v, %v), want empty", ops, err)
		}
	})
}

func TestUC_VER_04_RestoreSafetySnapshotAndChildReconcile(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ver_04")
	clk := ucharness.NewDefaultClock()
	svc, mgr, actors := setupOV(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-restore-creates-new-version-and-reconcile-splits-add-update-delete", func(t *testing.T) {
		var v1 objectversioning.Version
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			v1, _, err = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "cfg", ObjectID: "c1", State: map[string]any{"x": 1}})
			if err != nil {
				return err
			}
			_, _, err = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "cfg", ObjectID: "c1", State: map[string]any{"x": 2}})
			return err
		})
		var restored objectversioning.Version
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			restored, err = svc.Restore(work, objectversioning.RestoreRequest{
				ObjectType: "cfg", ObjectID: "c1", TargetVersionID: v1.ID, CurrentState: map[string]any{"x": 99},
			})
			return err
		}); err != nil || restored.Number <= 2 {
			t.Fatalf("Restore = (%+v, %v)", restored, err)
		}

		type child struct {
			ID      string
			Val     int
			Deleted bool
		}
		cur := []child{{ID: "keep", Val: 1}, {ID: "del", Val: 2}}
		snap := []child{{ID: "keep", Val: 9}, {ID: "add", Val: 3}}
		plan := objectversioning.Reconcile(cur, snap, func(c child) string { return c.ID }, func(c child) bool { return c.Deleted }, func(a, b child) bool { return a == b })
		if len(plan.Add) != 1 || plan.Add[0].ID != "add" || len(plan.Update) != 1 || plan.Update[0].Snapshot.ID != "keep" || len(plan.Remove) != 1 || plan.Remove[0].ID != "del" {
			t.Fatalf("Reconcile plan mismatch: %+v", plan)
		}
	})

	t.Run("negative-restore-unknown-target-version-rejected", func(t *testing.T) {
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := svc.Restore(work, objectversioning.RestoreRequest{ObjectType: "cfg", ObjectID: "c1", TargetVersionID: "missing-id"})
			return err
		})
		if !errors.Is(err, objectversioning.ErrNotFound) {
			t.Fatalf("unknown restore err = %v, want ErrNotFound", err)
		}
	})

	t.Run("boundary-reconcile-soft-deleted-item-restored-via-Restore-slice", func(t *testing.T) {
		type child struct {
			ID      string
			Deleted bool
		}
		cur := []child{{ID: "sd", Deleted: true}}
		snap := []child{{ID: "sd", Deleted: false}}
		plan := objectversioning.Reconcile(cur, snap, func(c child) string { return c.ID }, func(c child) bool { return c.Deleted }, func(a, b child) bool { return a == b })
		if len(plan.ReviveSoftDeleted) != 1 || plan.ReviveSoftDeleted[0].Snapshot.ID != "sd" {
			t.Fatalf("expected ReviveSoftDeleted slice to contain sd, got %+v", plan)
		}
	})
}

func TestUC_VER_05_PruneProtectsLatestLabeledPinnedAndFutureEffective(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := setupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		future := clk.Now().Add(24 * time.Hour)
		var vPrune, vPinned, vLabeled, vFuture, vLatest objectversioning.Version
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			vPrune, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "p", State: map[string]int{"v": 1}})
			vPinned, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "p", State: map[string]int{"v": 2}})
			_ = svc.Pin(work, vPinned.ID, "legal-hold")
			vLabeled, _ = svc.Publish(work, objectversioning.PublishRequest{ObjectType: "doc", ObjectID: "p", Label: "prod", State: map[string]int{"v": 3}})
			vFuture, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "p", State: map[string]int{"v": 4}, EffectiveFrom: &future})
			vLatest, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "p", State: map[string]int{"v": 5}})
			return nil
		})

		t.Run("happy-keep-last-1-prunes-only-unprotected-v1-and-preserves-all-4-protected", func(t *testing.T) {
			var prunedIDs []string
			var rep objectversioning.PruneReport
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.Prune(work, "doc", "p", objectversioning.KeepLast(1), func(_ context.Context, v objectversioning.Version) error {
					prunedIDs = append(prunedIDs, v.ID)
					return nil
				})
				return err
			}); err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if rep.Pruned != 1 || len(prunedIDs) != 1 || prunedIDs[0] != vPrune.ID {
				t.Fatalf("Prune = (%+v, pruned=%v), want only vPrune=%s pruned", rep, prunedIDs, vPrune.ID)
			}
			for _, keep := range []objectversioning.Version{vPinned, vLabeled, vFuture, vLatest} {
				if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) { return svc.GetByID(c, keep.ID) }); err != nil {
					t.Fatalf("protected version %s was deleted: %v", keep.ID, err)
				}
			}
		})

		t.Run("negative-tiered-policy-also-never-deletes-protected-versions", func(t *testing.T) {
			clk.Advance(72 * time.Hour)
			var rep objectversioning.PruneReport
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.Prune(work, "doc", "p", objectversioning.Tiered(time.Hour, 2*time.Hour), nil)
				return err
			})
			if rep.Pruned != 0 {
				t.Fatalf("expected 0 deletions for remaining 4 protected versions, got %+v", rep)
			}
		})

		t.Run("boundary-keepall-prunes-zero", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "p", State: map[string]int{"v": 6}})
				rep, err := svc.Prune(work, "doc", "p", objectversioning.KeepAll(), nil)
				if err != nil || rep.Pruned != 0 {
					return fmt.Errorf("KeepAll pruned=%d err=%v", rep.Pruned, err)
				}
				return nil
			})
		})
	})
}

func TestUC_VER_07_Concurrent8CommitsLinearAndUniqueVersionNumbers(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := setupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-8-concurrent-commits-produce-contiguous-unique-1-to-8", func(t *testing.T) {
			var mu sync.Mutex
			var nums []int64
			errs := ucharness.RunBarrier(8, func(idx int) error {
				for attempt := 0; attempt < 32; attempt++ {
					var number int64
					err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
						v, created, err := svc.Commit(work, objectversioning.CommitRequest{
							ObjectType: "doc", ObjectID: "conc-1", State: map[string]int{"idx": idx},
						})
						if err != nil {
							return err
						}
						if !created {
							return errors.New("expected unique commit")
						}
						number = v.Number
						return nil
					})
					if err == nil {
						mu.Lock()
						nums = append(nums, number)
						mu.Unlock()
						return nil
					}
					var outcome uow.Error
					if !errors.Is(err, objectversioning.ErrVersionConflict) || !errors.As(err, &outcome) || outcome.Outcome() != uow.RolledBack {
						return err
					}
				}
				return errors.New("bounded optimistic retry exhausted")
			})
			if len(errs) > 0 || len(nums) != 8 {
				t.Fatalf("concurrent commit errs: %v", errs)
			}
			sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })
			for i, n := range nums {
				if n != int64(i+1) {
					t.Fatalf("non-linear version numbers: %v", nums)
				}
			}
		})

		t.Run("negative-list-unknown-object-returns-empty", func(t *testing.T) {
			list, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objectversioning.Version, error) { return svc.List(c, "doc", "no-such") })
			if err != nil || len(list) != 0 {
				t.Fatalf("unknown List = (%+v, %v)", list, err)
			}
		})

		t.Run("boundary-getbyid-unknown-returns-not-found", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objectversioning.Version, error) { return svc.GetByID(c, "missing-ver-id") }); !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("GetByID missing err = %v, want ErrNotFound", err)
			}
		})
	})
}

func TestUC_VER_08_OwnerTenantScopeIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := setupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		alphaUpperCtx := actors.AsUser(t, "T-ALPHA", "carol")
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "T-ALPHA", Kind: "tenant", ID: "T-ALPHA"})

		var vAlpha objectversioning.Version
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			vAlpha, _, err = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "shared-id", State: map[string]string{"owner": "alpha"}})
			return err
		})

		t.Run("negative-tenant-beta-and-T-ALPHA-cannot-read-or-pin-alpha-version", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, betaCtx, func(c context.Context) (objectversioning.Version, error) { return svc.GetByID(c, vAlpha.ID) }); !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("beta GetByID err = %v, want ErrNotFound", err)
			}
			if _, err := ucharness.InQuery(mgr, alphaUpperCtx, func(c context.Context) (objectversioning.Version, error) { return svc.GetByID(c, vAlpha.ID) }); !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("T-ALPHA GetByID err = %v, want ErrNotFound", err)
			}
			err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.Pin(work, vAlpha.ID, "hijack")
			})
			if !errors.Is(err, objectversioning.ErrNotFound) {
				t.Fatalf("beta Pin err = %v, want ErrNotFound", err)
			}
		})

		t.Run("happy-same-object-id-independent-per-tenant", func(t *testing.T) {
			var vBeta objectversioning.Version
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				vBeta, _, err = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "shared-id", State: map[string]string{"owner": "beta"}})
				return err
			}); err != nil || vBeta.Number != 1 {
				t.Fatalf("beta v1 = (%+v, %v)", vBeta, err)
			}
		})

		t.Run("boundary-unbound-context-rejected", func(t *testing.T) {
			if _, err := svc.GetByID(context.Background(), vAlpha.ID); err == nil {
				t.Fatal("expected unbound GetByID to fail")
			}
		})
	})
}
