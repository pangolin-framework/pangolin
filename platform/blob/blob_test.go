package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	bloblocal "github.com/pangolin-framework/pangolin/platform/blob/local"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func tenantScope(t *testing.T, tid string) context.Context {
	t.Helper()
	r, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, stubProv{})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type invoiceTag struct{}
type publicAssetTag struct{}

func TestBlobContainersTwoPhaseQuotaAndOrphanGC(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	defaultProv := blob.NewMemoryProvider()
	localProv, err := bloblocal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Open real SQLite DB with migration 4700003_blob.sql.
	sqlRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "blob.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer sqlRes.Pool().Close()
	dialect := sqlRes.Dialect()
	runner, err := migration.New(sqlRes.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"blob": blobdb.MigrationsFor(dialect.Engine),
	}), 4700003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}}); err != nil {
		t.Fatal(err)
	}
	metaStore, err := blobdb.NewStore(sqlRes.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	// Quota: tenant t1 gets 20 bytes total on "storage.invoices_bytes".
	quotaFn := func(_ context.Context, tenantID, feature string) (int64, error) {
		if feature == "storage.invoices_bytes" && tenantID == "t1" {
			return 20, nil
		}
		return -1, nil
	}
	reg, err := blob.NewRegistry(defaultProv, metaStore,
		blob.WithQuotaChecker(quotaFn),
		blob.WithClock(clock.Func(func() time.Time { return now })),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:           "invoices",
		Provider:       localProv,
		QuotaFeature:   "storage.invoices_bytes",
		MaxObjectBytes: 15,
		StagingTTL:     10 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:        "public-assets",
		MultiTenant: blob.BoolPtr(false),
	}); err != nil {
		t.Fatal(err)
	}

	invoices, err := blob.ContainerFor[invoiceTag](reg, "invoices")
	if err != nil {
		t.Fatal(err)
	}
	publicAssets, err := blob.ContainerFor[publicAssetTag](reg, "public-assets")
	if err != nil {
		t.Fatal(err)
	}
	// Fallback unregistered container resolves through defaultProvider with multi-tenant isolation.
	fallback, err := reg.Container("ad-hoc")
	if err != nil {
		t.Fatal(err)
	}

	ctxT1 := tenantScope(t, "t1")
	ctxT2 := tenantScope(t, "t2")

	// Multi-tenant container denies unbound context.
	if _, err := invoices.Stage(context.Background(), "a.pdf", "application/pdf", bytes.NewBufferString("hi")); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on unbound context, got %v", err)
	}
	// Host-global container works without scope binding.
	pubObj, err := publicAssets.Stage(context.Background(), "logo.png", "image/png", bytes.NewBufferString("PNGDATA"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publicAssets.Commit(context.Background(), pubObj.ID); err != nil {
		t.Fatal(err)
	}

	// Object size cap rejects > 15 bytes.
	if _, err := invoices.Stage(ctxT1, "big.pdf", "application/pdf", bytes.NewBufferString("0123456789ABCDEF")); !errors.Is(err, blob.ErrObjectTooLarge) {
		t.Fatalf("expected ErrObjectTooLarge, got %v", err)
	}

	// Two-phase upload: Stage -> cannot Open before Commit -> Commit -> Open works for t1, denied for t2!
	obj1, err := invoices.Stage(ctxT1, "inv-1.pdf", "application/pdf", bytes.NewBufferString("hello-12345")) // 11 bytes
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoices.Open(ctxT1, obj1.ID); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("staged blob should not be openable before Commit, got %v", err)
	}
	if _, err := invoices.Commit(ctxT1, obj1.ID); err != nil {
		t.Fatal(err)
	}
	_, rc, err := invoices.Open(ctxT1, obj1.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(raw) != "hello-12345" {
		t.Fatalf("expected hello-12345, got %q", raw)
	}
	// Tenant t2 cannot read t1's blob!
	if _, _, err := invoices.Open(ctxT2, obj1.ID); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("cross-tenant blob open should fail with ErrNotFound, got %v", err)
	}

	// Quota enforcement: 11 bytes already used; staging 10 more bytes exceeds 20-byte quota!
	if _, err := invoices.Stage(ctxT1, "inv-2.pdf", "application/pdf", bytes.NewBufferString("0123456789")); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	// Staging 8 bytes fits (11 + 8 = 19 <= 20), leave uncommitted to become orphan!
	orphan, err := invoices.Stage(ctxT1, "abandoned.pdf", "application/pdf", bytes.NewBufferString("12345678"))
	if err != nil {
		t.Fatal(err)
	}
	usage, err := invoices.Usage(ctxT1)
	if err != nil || usage.CommittedBytes != 11 || usage.StagedBytes != 8 || usage.ObjectCount != 1 {
		t.Fatalf("unexpected usage: %+v err=%v", usage, err)
	}

	// Fallback container works transparently.
	fbObj, err := fallback.Stage(ctxT1, "note.txt", "text/plain", bytes.NewBufferString("fallback"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fallback.Commit(ctxT1, fbObj.ID); err != nil {
		t.Fatal(err)
	}

	// Advance clock past StagingTTL + mark obj1 deleting -> Orphan GC cleans both physically and in DB!
	if _, err := invoices.MarkDeleting(ctxT1, obj1.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(15 * time.Minute)
	rep, err := reg.CollectOrphans(context.Background(), 50)
	if err != nil || rep.Scanned != 2 || rep.Deleted != 2 || rep.Failed != 0 {
		t.Fatalf("unexpected GC report: %+v err=%v", rep, err)
	}
	if exists, _ := localProv.Exists(context.Background(), orphan.StorageKey); exists {
		t.Fatal("orphan physical file should have been deleted by GC")
	}
	usageAfter, _ := invoices.Usage(ctxT1)
	if usageAfter.CommittedBytes != 0 || usageAfter.StagedBytes != 0 {
		t.Fatalf("expected zero usage after GC, got %+v", usageAfter)
	}

	// Path traversal rejected by local provider.
	if err := localProv.Put(context.Background(), "../escape.txt", bytes.NewBufferString("x"), 1, "text/plain"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on path traversal, got %v", err)
	}
}

type failingPutProvider struct {
	*blob.MemoryProvider
	failPut atomic.Bool
	delErr  error
}

func (p *failingPutProvider) Put(ctx context.Context, key string, r io.Reader, n int64, ct string) error {
	if p.failPut.Load() {
		// Simulate partial write + crash/network failure.
		_ = p.MemoryProvider.Put(ctx, key, bytes.NewReader([]byte("partial")), 7, ct)
		return errors.New("provider put interrupted")
	}
	return p.MemoryProvider.Put(ctx, key, r, n, ct)
}

func (p *failingPutProvider) Delete(ctx context.Context, key string) error {
	if p.delErr != nil {
		return p.delErr
	}
	return p.MemoryProvider.Delete(ctx, key)
}

func TestBlobHardQuotaConcurrencyAndStageFailureCleanup(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "blob_hard_quota.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"blob": blobdb.MigrationsFor(d.Engine),
	}), 4700003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}}); err != nil {
		t.Fatal(err)
	}
	st, err := blobdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	fk := clock.NewFake(clock.SentinelTime)
	prov := &failingPutProvider{MemoryProvider: blob.NewMemoryProvider()}
	reg, err := blob.NewRegistry(prov, st,
		blob.WithClock(fk),
		blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 100, nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:         "docs",
		QuotaFeature: "storage.bytes",
		StagingTTL:   time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Container("docs")
	ctxT1 := tenantScope(t, "t1")

	// 1. R-08: 8 concurrent 60-byte uploads against 100-byte hard quota -> STRICTLY 1 succeeds, 7 fail with ErrQuotaExceeded!
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, quotaCount atomic.Int32
	payload := bytes.Repeat([]byte("a"), 60)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := c.Stage(ctxT1, "f.bin", "application/octet-stream", bytes.NewReader(payload))
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, blob.ErrQuotaExceeded) {
				quotaCount.Add(1)
			} else {
				t.Errorf("worker %d unexpected err: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if okCount.Load() != 1 || quotaCount.Load() != 7 {
		t.Fatalf("R-08 hard quota violated: ok=%d quotaErr=%d", okCount.Load(), quotaCount.Load())
	}
	u, _ := c.Usage(ctxT1)
	if u.StagedBytes != 60 {
		t.Fatalf("expected StagedBytes=60, got %+v", u)
	}

	// 2. R-09: Provider.Put failure immediately cleans up metadata, releases quota, and deletes partial physical object!
	fk.Advance(2 * time.Minute)
	if rep, err := reg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 1 {
		t.Fatalf("GC before R-09 failed: %+v %v", rep, err)
	}
	prov.failPut.Store(true)
	if _, err := c.Stage(ctxT1, "crash.bin", "application/octet-stream", bytes.NewReader(payload)); err == nil {
		t.Fatal("expected Stage error on Put failure")
	}
	prov.failPut.Store(false)
	// Quota was released cleanly, so a full 100-byte upload succeeds immediately!
	if _, err := c.Stage(ctxT1, "full.bin", "application/octet-stream", bytes.NewReader(bytes.Repeat([]byte("b"), 100))); err != nil {
		t.Fatalf("quota was not released after Put failure: %v", err)
	}

	// 3. Round 1 P1 #1: When Provider.Put AND Provider.Delete both fail transiently,
	// Stage MUST release quota while RETAINING the StateDeleting DB record so
	// CollectOrphans can later retry physical deletion. The failed Put of R-09
	// left a fenced tombstone; after its fence this sweep removes it as well.
	fk.Advance(2 * time.Minute)
	if rep, err := reg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 2 {
		t.Fatalf("GC before P1#1 failed: %+v %v", rep, err)
	}
	prov.failPut.Store(true)
	prov.delErr = errors.New("storage delete transient failure")
	if _, err := c.Stage(ctxT1, "orphan.bin", "application/octet-stream", bytes.NewReader(payload)); err == nil {
		t.Fatal("expected Stage error on Put failure")
	}
	// A failed Put has an unknown remote outcome: the tombstone is hidden from
	// GC until its late-write fence (UploadLease) passes, then tracked for retry.
	if early, err := st.ListOrphans(ctx, fk.Now(), 10); err != nil || len(early) != 0 {
		t.Fatalf("fenced tombstone listed before its fence: %+v err=%v", early, err)
	}
	fk.Advance(time.Minute)
	orphans, err := st.ListOrphans(ctx, fk.Now(), 10)
	if err != nil || len(orphans) != 1 || orphans[0].State != blob.StateDeleting {
		t.Fatalf("expected 1 retained StateDeleting record for GC retry, got orphans=%+v err=%v", orphans, err)
	}
	// Once storage recovers, CollectOrphans deletes the physical object and DB record!
	prov.failPut.Store(false)
	prov.delErr = nil
	if rep, err := reg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 1 {
		t.Fatalf("CollectOrphans retry after transient Delete error failed: %+v %v", rep, err)
	}
	if left, _ := st.ListOrphans(ctx, fk.Now(), 10); len(left) != 0 {
		t.Fatalf("expected 0 orphans after GC retry, got %+v", left)
	}
	// Even when Provider.Delete reports ErrNotFound, a failed Put may still be
	// applied later: the fenced tombstone survives until GC re-deletes the key.
	prov.failPut.Store(true)
	prov.delErr = blob.ErrNotFound
	if _, err := c.Stage(ctxT1, "notfound.bin", "application/octet-stream", bytes.NewReader(payload)); err == nil {
		t.Fatal("expected Stage error on Put failure")
	}
	prov.failPut.Store(false)
	prov.delErr = nil
	fk.Advance(time.Minute)
	if left, _ := st.ListOrphans(ctx, fk.Now(), 10); len(left) != 1 || left[0].State != blob.StateDeleting {
		t.Fatalf("failed Put lost its fenced tombstone: %+v", left)
	}
	if rep, err := reg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 1 {
		t.Fatalf("CollectOrphans after fence failed: %+v %v", rep, err)
	}
}
