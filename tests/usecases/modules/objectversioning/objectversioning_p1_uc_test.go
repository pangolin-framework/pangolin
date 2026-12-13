package objectversioning_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pblob "github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SetupOV(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, extra ...ucharness.MigrationSource) (*objectversioning.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	sources := []ucharness.MigrationSource{
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.ObjectVersioningMigration(env.Engine),
	}
	sources = append(sources, extra...)
	ucharness.Migrate(t, env, sources...)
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

func TestUC_VER_06_PruneCallsOnPrunedHookAndHandlesHookError(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, mgr, actors := p1SetupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-on-pruned-hook-invoked-once-per-pruned-version", func(t *testing.T) {
			var v1, v2, v3, v4 objectversioning.Version
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				v1, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-ok", State: map[string]int{"v": 1}})
				v2, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-ok", State: map[string]int{"v": 2}})
				v3, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-ok", State: map[string]int{"v": 3}})
				var err error
				v4, _, err = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-ok", State: map[string]int{"v": 4}})
				return err
			}); err != nil {
				t.Fatalf("seed versions: %v", err)
			}

			calls := map[string]int{}
			var rep objectversioning.PruneReport
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.Prune(work, "doc", "hook-ok", objectversioning.KeepLast(1), func(_ context.Context, v objectversioning.Version) error {
					calls[v.ID]++
					return nil
				})
				return err
			}); err != nil {
				t.Fatalf("Prune: %v", err)
			}

			if rep.Evaluated != 4 || rep.Protected != 1 || rep.Pruned != 3 || rep.Failed != 0 {
				t.Fatalf("PruneReport = %+v, want Evaluated=4 Protected=1 Pruned=3 Failed=0", rep)
			}
			for _, pruned := range []objectversioning.Version{v1, v2, v3} {
				if calls[pruned.ID] != 1 {
					t.Fatalf("hook calls for %s = %d, want 1", pruned.ID, calls[pruned.ID])
				}
			}
			if calls[v4.ID] != 0 {
				t.Fatalf("latest version %s should not trigger OnPrunedHook", v4.ID)
			}
		})

		t.Run("negative-hook-error-increments-failed-and-continues-remaining", func(t *testing.T) {
			var v1, v2 objectversioning.Version
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				v1, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-err", State: map[string]int{"v": 1}})
				v2, _, _ = svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-err", State: map[string]int{"v": 2}})
				_, _, err := svc.Commit(work, objectversioning.CommitRequest{ObjectType: "doc", ObjectID: "hook-err", State: map[string]int{"v": 3}})
				return err
			}); err != nil {
				t.Fatalf("seed hook-err versions: %v", err)
			}

			hookErr := errors.New("external cleanup failed")
			hooked := map[string]int{}
			var rep objectversioning.PruneReport
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.Prune(work, "doc", "hook-err", objectversioning.KeepLast(1), func(_ context.Context, v objectversioning.Version) error {
					hooked[v.ID]++
					if v.ID == v1.ID {
						return hookErr
					}
					return nil
				})
				return err
			}); err != nil {
				t.Fatalf("Prune should return report with Failed count rather than aborting: %v", err)
			}

			if rep.Pruned != 1 || rep.Failed != 1 || hooked[v1.ID] != 1 || hooked[v2.ID] != 1 {
				t.Fatalf("PruneReport = %+v hooked=%+v, want Pruned=1 Failed=1 and both hooks called once", rep, hooked)
			}
		})

		t.Run("boundary-invalid-retention-policy-rejected-and-nil-hook-safe", func(t *testing.T) {
			if _, err := ucharness.InCommand(mgr, alphaCtx, func(c context.Context) (objectversioning.PruneReport, error) {
				return svc.Prune(c, "doc", "hook-ok", objectversioning.KeepLast(-1), nil)
			}); !errors.Is(err, objectversioning.ErrInvalid) {
				t.Fatalf("KeepLast(-1) err = %v, want ErrInvalid", err)
			}
			rep, err := ucharness.InCommand(mgr, alphaCtx, func(c context.Context) (objectversioning.PruneReport, error) {
				return svc.Prune(c, "doc", "hook-ok", objectversioning.KeepLast(1), nil)
			})
			if err != nil || rep.Evaluated != 1 || rep.Protected != 1 || rep.Pruned != 0 {
				t.Fatalf("Prune with single latest version and nil hook = (%+v, %v)", rep, err)
			}
		})
	})
}

func TestUC_VER_09_BlobBridgePreservesHistoryOnOverwriteAndReclaimsOnPrune(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		ovSvc, mgr, actors := p1SetupOV(t, env, clk, ucharness.BlobMigration(env.Engine))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		hook, err := ovblob.NewOverwriteHook(ovSvc)
		if err != nil {
			t.Fatalf("ovblob.NewOverwriteHook: %v", err)
		}
		memProv := pblob.NewMemoryProvider()
		appBlobStore, err := blobdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatalf("blobdb.NewStore(AppDB): %v", err)
		}
		workerBlobStore, err := blobdb.NewStore(env.WorkerDB, env.Dialect)
		if err != nil {
			t.Fatalf("blobdb.NewStore(WorkerDB): %v", err)
		}
		quotaLimit := int64(27)
		reg, err := pblob.NewRegistry(
			memProv,
			appBlobStore,
			pblob.WithClock(clk),
			pblob.WithOverwritePolicy(hook),
			pblob.WithQuotaChecker(func(_ context.Context, _ string, _ string) (int64, error) {
				return quotaLimit, nil
			}),
		)
		if err != nil {
			t.Fatalf("pblob.NewRegistry: %v", err)
		}
		if err := reg.Register(pblob.ContainerConfig{Name: "docs", QuotaFeature: "storage_bytes"}); err != nil {
			t.Fatalf("reg.Register: %v", err)
		}
		gcReg, err := pblob.NewRegistry(memProv, workerBlobStore, pblob.WithClock(clk))
		if err != nil {
			t.Fatalf("pblob.NewRegistry(worker): %v", err)
		}
		if err := gcReg.Register(pblob.ContainerConfig{Name: "docs"}); err != nil {
			t.Fatalf("gcReg.Register: %v", err)
		}
		c, err := reg.Container("docs")
		if err != nil {
			t.Fatalf("reg.Container: %v", err)
		}

		objID, err := ovblob.ObjectID("docs", "manual.pdf")
		if err != nil {
			t.Fatalf("ovblob.ObjectID: %v", err)
		}

		s1, err := c.Stage(alphaCtx, "manual.pdf", "application/pdf", strings.NewReader("v1-bytes!")) // 9 bytes
		if err != nil {
			t.Fatalf("Stage v1: %v", err)
		}
		o1, err := ucharness.InCommand(mgr, alphaCtx, func(work context.Context) (pblob.Object, error) {
			return c.Commit(work, s1.ID)
		})
		if err != nil {
			t.Fatalf("Commit v1: %v", err)
		}
		// Archiving commits with the replacement: Stage outside, replace inside the UOW.
		overwrite := func(existingID, content string) (pblob.Object, error) {
			staged, err := c.Stage(alphaCtx, "manual.pdf", "application/pdf", strings.NewReader(content))
			if err != nil {
				return pblob.Object{}, err
			}
			return ucharness.InCommand(mgr, alphaCtx, func(work context.Context) (pblob.Object, error) {
				return c.OverwriteFromStaged(work, existingID, staged.ID)
			})
		}
		o2, err := overwrite(o1.ID, "v2-bytes!") // 9 bytes
		if err != nil {
			t.Fatalf("Overwrite v2: %v", err)
		}
		if _, err = overwrite(o2.ID, "v3-bytes!"); err != nil { // 9 bytes
			t.Fatalf("Overwrite v3: %v", err)
		}

		t.Run("happy-overwrite-archives-blobs-and-prune-reclaims-file-and-quota", func(t *testing.T) {
			versions, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objectversioning.Version, error) {
				return ovSvc.List(c, ovblob.ObjectTypeBlob, objID)
			})
			if err != nil || len(versions) != 2 {
				t.Fatalf("List archived blob versions = (%d, %v), want 2", len(versions), err)
			}
			if exists, _ := memProv.Exists(alphaCtx, o1.StorageKey); !exists {
				t.Fatal("expected archived v1 physical blob to remain before prune")
			}
			before, err := c.Usage(alphaCtx)
			if err != nil || before.ObjectCount != 3 || before.CommittedBytes != 27 {
				t.Fatalf("Usage before prune = (%+v, %v), want 3 objs / 27 bytes", before, err)
			}

			// Quota is full at 27/27 bytes; staging another 9 bytes fails before prune.
			if _, err := c.Stage(alphaCtx, "extra.pdf", "application/pdf", strings.NewReader("new-bytes")); err == nil {
				t.Fatal("expected Stage to fail while quota 27/27 is full")
			}

			rep, err := ucharness.InCommand(mgr, alphaCtx, func(c context.Context) (objectversioning.PruneReport, error) {
				return ovSvc.Prune(c, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(reg))
			})
			if err != nil || rep.Pruned != 1 || rep.Failed != 0 {
				t.Fatalf("Prune = (%+v, %v), want Pruned=1 Failed=0", rep, err)
			}
			after, err := c.Usage(alphaCtx)
			if err != nil || after.ObjectCount != 2 || after.CommittedBytes != 18 {
				t.Fatalf("Usage after prune = (%+v, %v), want 2 objs / 18 bytes", after, err)
			}
			// Reclaimed quota immediately permits staging a new 9-byte file, and
			// post-commit worker CollectOrphans removes the physical bytes.
			if _, err := c.Stage(alphaCtx, "extra.pdf", "application/pdf", strings.NewReader("new-bytes")); err != nil {
				t.Fatalf("expected Stage to succeed after quota reclaim: %v", err)
			}
			if gcRep, err := gcReg.CollectOrphans(context.Background(), 10); err != nil || gcRep.Deleted != 1 {
				t.Fatalf("worker CollectOrphans = (%+v, %v), want Deleted=1", gcRep, err)
			}
			if exists, _ := memProv.Exists(alphaCtx, o1.StorageKey); exists {
				t.Fatal("expected pruned v1 physical blob to be deleted by worker GC")
			}
			if exists, _ := memProv.Exists(alphaCtx, o2.StorageKey); !exists {
				t.Fatal("expected retained v2 physical blob to remain")
			}
		})

		t.Run("negative-pinned-archived-blob-cannot-be-pruned-or-deleted", func(t *testing.T) {
			versions, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objectversioning.Version, error) {
				return ovSvc.List(c, ovblob.ObjectTypeBlob, objID)
			})
			if err != nil || len(versions) != 1 {
				t.Fatalf("List remaining archived version = (%d, %v)", len(versions), err)
			}
			if err := ucharness.Exec(mgr, alphaCtx, func(c context.Context) error { return ovSvc.Pin(c, versions[0].ID, "legal-hold") }); err != nil {
				t.Fatalf("Pin: %v", err)
			}
			rep, err := ucharness.InCommand(mgr, alphaCtx, func(c context.Context) (objectversioning.PruneReport, error) {
				return ovSvc.Prune(c, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(0), ovblob.PruneCleanup(reg))
			})
			if err != nil || rep.Pruned != 0 {
				t.Fatalf("Prune pinned blob = (%+v, %v), want Pruned=0", rep, err)
			}
			if exists, _ := memProv.Exists(alphaCtx, o2.StorageKey); !exists {
				t.Fatal("pinned blob physical storage was deleted")
			}
		})

		t.Run("boundary-delimiter-injection-in-container-name-rejected", func(t *testing.T) {
			if _, err := ovblob.ObjectID("bad:container", "file.pdf"); !errors.Is(err, objectversioning.ErrInvalid) {
				t.Fatalf("ObjectID(':') err = %v, want ErrInvalid", err)
			}
			if _, err := ovblob.ObjectID("bad/container", "file.pdf"); !errors.Is(err, objectversioning.ErrInvalid) {
				t.Fatalf("ObjectID('/') err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_VER_10_HTTPEndpointsAndPinRoutes(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ver_10")
	clk := ucharness.NewDefaultClock()
	svc, mgr, actors := p1SetupOV(t, env, clk)

	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(objectversioning.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}

	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	betaScope := scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objectversioning.PermissionManage, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objectversioning.PermissionRead, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "viewer", Kind: "user"}), Permission: objectversioning.PermissionRead, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: betaScope, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: objectversioning.PermissionManage, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: betaScope, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: objectversioning.PermissionRead, Decision: policy.Allow,
	})

	h, err := ovhttp.NewHandler(svc, authz)
	if err != nil {
		t.Fatalf("ovhttp.NewHandler: %v", err)
	}

	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	viewerCtx := actors.AsUser(t, "t-alpha", "viewer")
	betaCtx := actors.AsUser(t, "t-beta", "bob")
	noPermCtx := actors.AsUser(t, "t-alpha", "nobody")

	call := func(ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	var v1ID, v2ID string

	t.Run("happy-commit-list-label-diff-publish-asof-restore-and-pin-unpin-routes", func(t *testing.T) {
		rec1 := call(alphaCtx, http.MethodPost, "/object-versions/doc/d1/commit", `{"state":{"title":"v1"}}`)
		if rec1.Code != http.StatusCreated {
			t.Fatalf("commit v1=%d (%s)", rec1.Code, rec1.Body.String())
		}
		var c1 struct {
			Version objectversioning.Version `json:"version"`
			Created bool                     `json:"created"`
		}
		_ = json.Unmarshal(rec1.Body.Bytes(), &c1)
		v1ID = c1.Version.ID

		effTime := clk.Now().UTC().Add(30 * time.Minute)
		rec2 := call(alphaCtx, http.MethodPost, "/object-versions/doc/d1/publish", `{"state":{"title":"v2"},"label":"prod","effective_from":"`+effTime.Format(time.RFC3339)+`"}`)
		if rec2.Code != http.StatusOK {
			t.Fatalf("publish v2=%d (%s)", rec2.Code, rec2.Body.String())
		}
		var v2 objectversioning.Version
		_ = json.Unmarshal(rec2.Body.Bytes(), &v2)
		v2ID = v2.ID

		recList := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1?limit=10&offset=0", "")
		if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), v1ID) || !strings.Contains(recList.Body.String(), v2ID) {
			t.Fatalf("list=%d (%s)", recList.Code, recList.Body.String())
		}

		if recLbl := call(alphaCtx, http.MethodPut, "/object-versions/doc/d1/labels/review", `{"version_id":"`+v1ID+`"}`); recLbl.Code != http.StatusNoContent {
			t.Fatalf("setLabel=%d (%s)", recLbl.Code, recLbl.Body.String())
		}
		if recGetLbl := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1/labels/review", ""); recGetLbl.Code != http.StatusOK || !strings.Contains(recGetLbl.Body.String(), v1ID) {
			t.Fatalf("getByLabel=%d (%s)", recGetLbl.Code, recGetLbl.Body.String())
		}

		if recDiff := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1/diff?from="+v1ID+"&to="+v2ID, ""); recDiff.Code != http.StatusOK || !strings.Contains(recDiff.Body.String(), `"ops"`) {
			t.Fatalf("diff=%d (%s)", recDiff.Code, recDiff.Body.String())
		}

		if recAsOf := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1/as-of?at="+effTime.Add(time.Minute).Format(time.RFC3339), ""); recAsOf.Code != http.StatusOK || !strings.Contains(recAsOf.Body.String(), v2ID) {
			t.Fatalf("as-of=%d (%s)", recAsOf.Code, recAsOf.Body.String())
		}

		// Pin v1 via HTTP, verify Prune protects it, then unpin v1 via HTTP!
		// First move 'review' label away from v1 so only the pin protects v1.
		_ = call(alphaCtx, http.MethodPut, "/object-versions/doc/d1/labels/review", `{"version_id":"`+v2ID+`"}`)
		if recPin := call(alphaCtx, http.MethodPost, "/object-versions/versions/"+v1ID+"/pins/audit-hold", ""); recPin.Code != http.StatusNoContent {
			t.Fatalf("pin=%d (%s)", recPin.Code, recPin.Body.String())
		}
		var rep objectversioning.PruneReport
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			rep, err = svc.Prune(work, "doc", "d1", objectversioning.KeepLast(1), nil)
			return err
		})
		if rep.Pruned != 0 {
			t.Fatalf("expected pinned v1 to be protected from Prune, got %+v", rep)
		}
		if recUnpin := call(alphaCtx, http.MethodDelete, "/object-versions/versions/"+v1ID+"/pins/audit-hold", ""); recUnpin.Code != http.StatusNoContent {
			t.Fatalf("unpin=%d (%s)", recUnpin.Code, recUnpin.Body.String())
		}

		// Restore endpoint
		if recRes := call(alphaCtx, http.MethodPost, "/object-versions/doc/d1/restore", `{"target_version_id":"`+v1ID+`","note":"rollback"}`); recRes.Code != http.StatusCreated {
			t.Fatalf("restore=%d (%s)", recRes.Code, recRes.Body.String())
		}
	})

	t.Run("negative-permission-denied-and-cross-tenant-pin-rejected", func(t *testing.T) {
		if rec := call(viewerCtx, http.MethodPost, "/object-versions/versions/"+v1ID+"/pins/hold", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("viewer pin=%d, want 403", rec.Code)
		}
		if rec := call(noPermCtx, http.MethodGet, "/object-versions/doc/d1", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("noPerm list=%d, want 403", rec.Code)
		}
		if rec := call(betaCtx, http.MethodPost, "/object-versions/versions/"+v1ID+"/pins/hijack", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant pin=%d, want 404 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("boundary-invalid-pagination-timestamp-and-malformed-json-return-400", func(t *testing.T) {
		if rec := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1?limit=0", ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("limit=0 status=%d, want 400", rec.Code)
		}
		if rec := call(viewerCtx, http.MethodGet, "/object-versions/doc/d1/as-of?at=not-a-timestamp", ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad as-of status=%d, want 400", rec.Code)
		}
		if rec := call(alphaCtx, http.MethodPost, "/object-versions/doc/d1/commit", `{bad`); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad json status=%d, want 400", rec.Code)
		}
	})
}

type flakyDeleteProvider struct {
	*pblob.MemoryProvider
	failDelete bool
}

func (p *flakyDeleteProvider) Delete(ctx context.Context, key string) error {
	if p.failDelete {
		return errors.New("storage provider transient outage")
	}
	return p.MemoryProvider.Delete(ctx, key)
}

type flakyFinalizeStore struct {
	pblob.MetadataStore
	failFinalize bool
}

func (s *flakyFinalizeStore) FinalizeOrphan(ctx context.Context, id string, observedFence *time.Time, now time.Time) (bool, error) {
	if s.failFinalize {
		return false, errors.New("metadata finalize transient outage")
	}
	return s.MetadataStore.FinalizeOrphan(ctx, id, observedFence, now)
}

func TestUC_VER_11_BlobBridgePruneRollbackRetryAndSharedReferenceSafety(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		ovSvc, _, actors := p1SetupOV(t, env, clk, ucharness.BlobMigration(env.Engine))
		faultRes := ucharness.NewFaultResource(env.Resource)
		faultEnv := *env
		faultEnv.Resource = faultRes
		mgr := faultEnv.NewUOW()
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		hook, err := ovblob.NewOverwriteHook(ovSvc)
		if err != nil {
			t.Fatal(err)
		}
		prov := &flakyDeleteProvider{MemoryProvider: pblob.NewMemoryProvider()}
		appBlobStore, err := blobdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		workerBlobStore, err := blobdb.NewStore(env.WorkerDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := pblob.NewRegistry(
			prov,
			appBlobStore,
			pblob.WithClock(clk),
			pblob.WithOverwritePolicy(hook),
			pblob.WithQuotaChecker(func(_ context.Context, _ string, _ string) (int64, error) { return 100, nil }),
		)
		if err != nil {
			t.Fatal(err)
		}
		if err := reg.Register(pblob.ContainerConfig{Name: "docs", QuotaFeature: "storage_bytes"}); err != nil {
			t.Fatal(err)
		}
		c, err := reg.Container("docs")
		if err != nil {
			t.Fatal(err)
		}

		objectsTbl := env.Observer.Table("pangolin_blob", "objects")
		quotasTbl := env.Observer.Table("pangolin_blob", "quotas")
		versionsTbl := env.Observer.Table("pangolin_objectversioning", "versions")
		p1 := env.Observer.Placeholder(1)
		reservedQuota := func() int64 {
			var q int64
			if err := env.Observer.Row("SELECT COALESCE(SUM(reserved_bytes), 0) FROM " + quotasTbl).Scan(&q); err != nil {
				t.Fatalf("observer quota: %v", err)
			}
			return q
		}
		stageAndCommit := func(logical, body string) pblob.Object {
			st, err := c.Stage(alphaCtx, logical, "application/pdf", strings.NewReader(body))
			if err != nil {
				t.Fatalf("Stage(%s): %v", logical, err)
			}
			out, err := ucharness.InCommand(mgr, alphaCtx, func(work context.Context) (pblob.Object, error) {
				return c.Commit(work, st.ID)
			})
			if err != nil {
				t.Fatalf("Commit(%s): %v", logical, err)
			}
			return out
		}
		overwriteWith := func(logical, existingID, body string) pblob.Object {
			st, err := c.Stage(alphaCtx, logical, "application/pdf", strings.NewReader(body))
			if err != nil {
				t.Fatalf("Stage overwrite(%s): %v", logical, err)
			}
			out, err := ucharness.InCommand(mgr, alphaCtx, func(work context.Context) (pblob.Object, error) {
				return c.OverwriteFromStaged(work, existingID, st.ID)
			})
			if err != nil {
				t.Fatalf("OverwriteFromStaged(%s): %v", logical, err)
			}
			return out
		}

		t.Run("negative-outer-rollback-and-hook-error-preserve-version-metadata-quota-and-bytes", func(t *testing.T) {
			o1 := stageAndCommit("rb.pdf", "rb-v1-data") // 10 bytes
			o2 := overwriteWith("rb.pdf", o1.ID, "rb-v2-data")
			_ = overwriteWith("rb.pdf", o2.ID, "rb-v3-data")
			objID, _ := ovblob.ObjectID("docs", "rb.pdf")
			beforeQuota := reservedQuota()

			// 1. Explicit outer business rollback after PruneCleanup.
			abortErr := errors.New("outer-abort")
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, perr := ovSvc.Prune(work, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(reg)); perr != nil {
					return perr
				}
				return abortErr
			})
			if !errors.Is(err, abortErr) {
				t.Fatalf("outer rollback err = %v, want abortErr", err)
			}

			// 2. CommitUnknown where underlying DB transaction rolled back.
			faultRes.InjectCommitUnknownOutcome(false)
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, perr := ovSvc.Prune(work, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(reg))
				return perr
			})
			faultRes.InjectCommitUnknown(false)
			if !errors.Is(err, uow.ErrCommitUnknown) {
				t.Fatalf("commit unknown err = %v, want ErrCommitUnknown", err)
			}

			// 3. Hook failure inside UOW marks UOW rollback-only even though Service.Prune catches hook errors.
			regMissingSvc, _ := pblob.NewRegistry(prov, appBlobStore, pblob.WithClock(clk))
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, perr := ovSvc.Prune(work, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(regMissingSvc))
				return perr
			})
			if !errors.Is(err, uow.ErrRollbackOnly) {
				t.Fatalf("hook failure inside UOW = %v, want ErrRollbackOnly", err)
			}

			if env.Observer.Count(t, versionsTbl, "object_id="+p1, objID) != 2 {
				t.Fatal("rolled-back prune deleted version rows")
			}
			if env.Observer.Count(t, objectsTbl, "id="+p1+" AND state='committed'", o1.ID) != 1 {
				t.Fatal("rolled-back prune mutated o1 state")
			}
			if exists, _ := prov.Exists(alphaCtx, o1.StorageKey); !exists {
				t.Fatal("rolled-back prune deleted o1 physical bytes before commit")
			}
			if got := reservedQuota(); got != beforeQuota {
				t.Fatalf("quota changed across rollbacks: got %d want %d", got, beforeQuota)
			}
		})

		t.Run("happy-commit-and-unknown-commit-reclaim-via-worker-retry-and-restart", func(t *testing.T) {
			o1 := stageAndCommit("retry.pdf", "rt-v1-data") // 10 bytes
			o2 := overwriteWith("retry.pdf", o1.ID, "rt-v2-data")
			_ = overwriteWith("retry.pdf", o2.ID, "rt-v3-data")
			objID, _ := ovblob.ObjectID("docs", "retry.pdf")
			beforeQuota := reservedQuota()

			// CommitUnknown where underlying transaction ACTUALLY COMMITTED:
			// version deletion and durable StateDeleting tombstone commit together!
			faultRes.InjectCommitUnknownOutcome(true)
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, perr := ovSvc.Prune(work, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(reg))
				return perr
			})
			faultRes.InjectCommitUnknown(false)
			if !errors.Is(err, uow.ErrCommitUnknown) {
				t.Fatalf("committed unknown err = %v, want ErrCommitUnknown", err)
			}
			if env.Observer.Count(t, versionsTbl, "object_id="+p1, objID) != 1 {
				t.Fatal("committed prune did not delete old version")
			}
			if env.Observer.Count(t, objectsTbl, "id="+p1+" AND state='deleting'", o1.ID) != 1 {
				t.Fatal("committed prune did not persist StateDeleting tombstone")
			}
			if got := reservedQuota(); got != beforeQuota-10 {
				t.Fatalf("quota after prune commit = %d, want %d", got, beforeQuota-10)
			}
			if exists, _ := prov.Exists(alphaCtx, o1.StorageKey); !exists {
				t.Fatal("physical bytes removed before worker sweep")
			}

			// Worker #1 experiences Provider.Delete failure, then DB FinalizeOrphan failure.
			flakyMeta := &flakyFinalizeStore{MetadataStore: workerBlobStore}
			worker1, err := pblob.NewRegistry(prov, flakyMeta, pblob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			_ = worker1.Register(pblob.ContainerConfig{Name: "docs"})

			prov.failDelete = true
			if rep, err := worker1.CollectOrphans(context.Background(), 10); err != nil || rep.Failed != 1 || rep.Deleted != 0 {
				t.Fatalf("worker1 provider failure = %+v %v", rep, err)
			}
			prov.failDelete = false
			flakyMeta.failFinalize = true
			if rep, err := worker1.CollectOrphans(context.Background(), 10); err != nil || rep.Failed != 1 || rep.Deleted != 0 {
				t.Fatalf("worker1 finalize failure = %+v %v", rep, err)
			}
			if env.Observer.Count(t, objectsTbl, "id="+p1+" AND state='deleting'", o1.ID) != 1 {
				t.Fatal("tombstone lost after finalize failure")
			}

			// Simulate worker crash/restart: brand-new worker Registry finishes reconciliation cleanly.
			worker2, err := pblob.NewRegistry(prov, workerBlobStore, pblob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			_ = worker2.Register(pblob.ContainerConfig{Name: "docs"})
			if rep, err := worker2.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 || rep.Failed != 0 {
				t.Fatalf("restarted worker2 sweep = %+v %v", rep, err)
			}
			if exists, _ := prov.Exists(alphaCtx, o1.StorageKey); exists {
				t.Fatal("o1 physical bytes survived restarted worker sweep")
			}
			if env.Observer.Count(t, objectsTbl, "id="+p1, o1.ID) != 0 {
				t.Fatal("o1 tombstone survived restarted worker sweep")
			}
			// Quota released exactly once across commit + 3 worker sweeps!
			if got := reservedQuota(); got != beforeQuota-10 {
				t.Fatalf("quota double-released across worker retries: got %d want %d", got, beforeQuota-10)
			}
		})

		t.Run("boundary-restored-version-sharing-blob-reference-protected-across-prune-and-gc", func(t *testing.T) {
			o1 := stageAndCommit("shared.pdf", "sh-v1-data") // 10 bytes
			o2 := overwriteWith("shared.pdf", o1.ID, "sh-v2-data")
			_ = overwriteWith("shared.pdf", o2.ID, "sh-v3-data")
			objID, _ := ovblob.ObjectID("docs", "shared.pdf")
			beforeQuota := reservedQuota()

			list, err := ucharness.InQuery(mgr, alphaCtx, func(q context.Context) ([]objectversioning.Version, error) {
				return ovSvc.List(q, ovblob.ObjectTypeBlob, objID)
			})
			if err != nil || len(list) != 2 {
				t.Fatalf("List = %d %v", len(list), err)
			}
			oldestV1 := list[len(list)-1] // archives o1

			// Restore oldestV1 (creating latest v3 pointing to o1), then Prune KeepLast(1):
			// both old v1 (o1) and v2 (o2) are pruned, but o1 is still referenced by v3!
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := ovSvc.Restore(work, objectversioning.RestoreRequest{
					ObjectType:      ovblob.ObjectTypeBlob,
					ObjectID:        objID,
					TargetVersionID: oldestV1.ID,
					Note:            "restore v1",
				}); err != nil {
					return err
				}
				rep, err := ovSvc.Prune(work, ovblob.ObjectTypeBlob, objID, objectversioning.KeepLast(1), ovblob.PruneCleanup(reg))
				if err != nil || rep.Pruned != 2 || rep.Failed != 0 {
					t.Fatalf("Prune after Restore = %+v %v, want Pruned=2 Failed=0", rep, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("Restore+Prune: %v", err)
			}

			worker, _ := pblob.NewRegistry(prov, workerBlobStore, pblob.WithClock(clk))
			_ = worker.Register(pblob.ContainerConfig{Name: "docs"})
			if rep, err := worker.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
				t.Fatalf("worker GC after shared-ref prune = %+v %v, want Deleted=1 (only o2)", rep, err)
			}
			if exists, _ := prov.Exists(alphaCtx, o2.StorageKey); exists {
				t.Fatal("unreferenced o2 bytes survived GC")
			}
			if exists, _ := prov.Exists(alphaCtx, o1.StorageKey); !exists {
				t.Fatal("shared o1 physical bytes deleted while still referenced by restored latest version")
			}
			if env.Observer.Count(t, objectsTbl, "id="+p1+" AND state='committed'", o1.ID) != 1 {
				t.Fatal("shared o1 metadata no longer committed")
			}
			if got := reservedQuota(); got != beforeQuota-10 {
				t.Fatalf("quota after shared-ref prune = %d, want %d", got, beforeQuota-10)
			}
		})
	})
}
