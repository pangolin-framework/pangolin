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
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SetupOV(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*objectversioning.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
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
		ovSvc, mgr, actors := p1SetupOV(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		hook, err := ovblob.NewOverwriteHook(ovSvc)
		if err != nil {
			t.Fatalf("ovblob.NewOverwriteHook: %v", err)
		}
		memProv := pblob.NewMemoryProvider()
		memMeta := pblob.NewMemoryMetadataStore()
		quotaLimit := int64(27)
		reg, err := pblob.NewRegistry(
			memProv,
			memMeta,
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
		o1, err := c.Commit(alphaCtx, s1.ID)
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
			if exists, _ := memProv.Exists(alphaCtx, o1.StorageKey); exists {
				t.Fatal("expected pruned v1 physical blob to be deleted")
			}
			if exists, _ := memProv.Exists(alphaCtx, o2.StorageKey); !exists {
				t.Fatal("expected retained v2 physical blob to remain")
			}
			after, err := c.Usage(alphaCtx)
			if err != nil || after.ObjectCount != 2 || after.CommittedBytes != 18 {
				t.Fatalf("Usage after prune = (%+v, %v), want 2 objs / 18 bytes", after, err)
			}

			// Reclaimed quota now permits staging a new 9-byte file.
			if _, err := c.Stage(alphaCtx, "extra.pdf", "application/pdf", strings.NewReader("new-bytes")); err != nil {
				t.Fatalf("expected Stage to succeed after quota reclaim: %v", err)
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
