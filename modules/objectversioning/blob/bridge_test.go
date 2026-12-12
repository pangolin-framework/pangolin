package blob_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pblob "github.com/pangolin-framework/pangolin/platform/blob"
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

func TestBlobVersioningBridgeOverwriteAndPruneCleanup(t *testing.T) {
	if _, err := ovblob.NewOverwriteHook(nil); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	var nilHook *ovblob.OverwriteHook
	if _, err := nilHook.BeforeOverwrite(context.Background(), pblob.Object{}, pblob.Object{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if err := ovblob.PruneCleanup(nil)(context.Background(), objectversioning.Version{}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovblob.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	ovStore, _ := ovdb.NewStore(res.Pool(), d)
	ovSvc, _ := objectversioning.NewService(ovStore)

	hook, err := ovblob.NewOverwriteHook(ovSvc)
	if err != nil {
		t.Fatal(err)
	}
	memProv := pblob.NewMemoryProvider()
	memMeta := pblob.NewMemoryMetadataStore()
	reg, err := pblob.NewRegistry(memProv, memMeta, pblob.WithOverwritePolicy(hook))
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("docs")
	if err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")
	mgr, err := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	s1, err := c.Stage(ctx, "report.pdf", "application/pdf", strings.NewReader("v1-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	o1, err := c.Commit(ctx, s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The snapshot must commit with the replacement: a standalone Overwrite is
	// refused before any version, replacement or quota change is written.
	if _, err := c.Overwrite(ctx, o1.ID, "report.pdf", "application/pdf", strings.NewReader("v2-bytes")); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("standalone Overwrite with archiving hook = %v, want UOW_REQUIRED", err)
	}
	if versions, err := ovSvc.List(ctx, ovblob.ObjectTypeBlob, "docs:report.pdf"); err != nil || len(versions) != 0 {
		t.Fatalf("refused overwrite left versions: %d %v", len(versions), err)
	}
	if _, _, err := c.Open(ctx, o1.ID); err != nil {
		t.Fatalf("refused overwrite replaced the original: %v", err)
	}
	overwrite := func(existingID, content string) (pblob.Object, error) {
		staged, err := c.Stage(ctx, "report.pdf", "application/pdf", strings.NewReader(content))
		if err != nil {
			return pblob.Object{}, err
		}
		var out pblob.Object
		err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			out, err = c.OverwriteFromStaged(work, existingID, staged.ID)
			return err
		})
		return out, err
	}
	// Overwrite o1 with v2 -> archives o1 as version 1 and preserves physical file!
	o2, err := overwrite(o1.ID, "v2-bytes")
	if err != nil {
		t.Fatal(err)
	}
	if exists, _ := memProv.Exists(ctx, o1.StorageKey); !exists {
		t.Fatal("expected archived v1 storage key to be preserved")
	}
	// Overwrite o2 with v3 -> archives o2 as version 2!
	if _, err = overwrite(o2.ID, "v3-bytes"); err != nil {
		t.Fatal(err)
	}

	versions, err := ovSvc.List(ctx, ovblob.ObjectTypeBlob, "docs:report.pdf")
	if err != nil || len(versions) != 2 {
		t.Fatalf("expected 2 archived blob versions, got %d %v", len(versions), err)
	}

	// Prune with KeepLast(1) + PruneCleanup -> physically deletes o1's blob AND reclaims o1's metadata quota!
	usageBefore, err := c.Usage(ctx)
	if err != nil || usageBefore.ObjectCount != 3 || usageBefore.CommittedBytes != 24 {
		t.Fatalf("usageBefore: %+v %v", usageBefore, err)
	}
	rep, err := ovSvc.Prune(ctx, ovblob.ObjectTypeBlob, "docs:report.pdf", objectversioning.KeepLast(1), ovblob.PruneCleanup(reg))
	if err != nil || rep.Pruned != 1 {
		t.Fatalf("Prune: %+v %v", rep, err)
	}
	if exists, _ := memProv.Exists(ctx, o1.StorageKey); exists {
		t.Fatal("expected pruned o1 physical blob to be deleted")
	}
	if exists, _ := memProv.Exists(ctx, o2.StorageKey); !exists {
		t.Fatal("expected retained o2 physical blob to still exist")
	}
	usageAfter, err := c.Usage(ctx)
	if err != nil || usageAfter.ObjectCount != 2 || usageAfter.CommittedBytes != 16 {
		t.Fatalf("expected metadata quota reclaimed (2 objs / 16 bytes), got %+v %v", usageAfter, err)
	}

	// Delimiter injection in container name rejected by ObjectID and BeforeOverwrite!
	if _, err := ovblob.ObjectID("a:b", "f.pdf"); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on ':' in container name, got %v", err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := hook.BeforeOverwrite(work, pblob.Object{ID: "x", Container: "a:b", LogicalName: "f.pdf"}, o2)
		return err
	}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on ':' container in BeforeOverwrite, got %v", err)
	}
	// PruneCleanup tolerates already-deleted metadata record cleanly.
	if err := ovblob.PruneCleanup(reg)(ctx, objectversioning.Version{Content: `{"object_id":"already-gone","container":"docs","storage_key":"missing-key"}`}); err != nil {
		t.Fatalf("expected nil on missing record/key in PruneCleanup, got %v", err)
	}

	// Bad JSON / missing fields in PruneCleanup.
	if err := ovblob.PruneCleanup(reg)(ctx, objectversioning.Version{Content: "{bad"}); err == nil {
		t.Fatal("expected json error")
	}
	if err := ovblob.PruneCleanup(reg)(ctx, objectversioning.Version{Content: "{}"}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}
	if err := ovblob.PruneCleanup(reg)(ctx, objectversioning.Version{Content: `{"container":"bad/name","storage_key":"k"}`}); err == nil {
		t.Fatal("expected bad container name error")
	}
	// Unscoped BeforeOverwrite propagates Commit error.
	if _, err := hook.BeforeOverwrite(context.Background(), o1, o2); err == nil {
		t.Fatal("expected error on unscoped BeforeOverwrite")
	}

	// Also test default nil OverwritePolicy in-place overwrite (marks old blob deleting).
	regDefault, _ := pblob.NewRegistry(pblob.NewMemoryProvider(), pblob.NewMemoryMetadataStore())
	cd, _ := regDefault.Container("docs")
	ds1, _ := cd.Stage(ctx, "a.txt", "text/plain", strings.NewReader("old"))
	do1, _ := cd.Commit(ctx, ds1.ID)
	if _, err := cd.Overwrite(ctx, do1.ID, "a.txt", "text/plain", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cd.Open(ctx, do1.ID); !errors.Is(err, pblob.ErrNotFound) {
		t.Fatalf("expected old blob marked deleting, got %v", err)
	}
}
