package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failingProvider struct {
	putErr error
	getErr error
	delErr error
}

func (f failingProvider) Put(context.Context, string, io.Reader, int64, string) error {
	return f.putErr
}
func (f failingProvider) Get(context.Context, string) (io.ReadCloser, error) { return nil, f.getErr }
func (f failingProvider) Delete(context.Context, string) error               { return f.delErr }
func (f failingProvider) Exists(context.Context, string) (bool, error)       { return false, nil }

type failingMetaStore struct {
	*blob.MemoryMetadataStore
	insertErr error
	listErr   error
	delErr    error
	usageErr  error
}

func (f failingMetaStore) ReserveAndInsertUploading(ctx context.Context, o blob.Object, limitBytes int64) error {
	if f.usageErr != nil {
		return f.usageErr
	}
	if f.insertErr != nil {
		return f.insertErr
	}
	return f.MemoryMetadataStore.ReserveAndInsertUploading(ctx, o, limitBytes)
}
func (f failingMetaStore) ListOrphans(ctx context.Context, now time.Time, limit int) ([]blob.Object, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.MemoryMetadataStore.ListOrphans(ctx, now, limit)
}
func (f failingMetaStore) FinalizeOrphan(ctx context.Context, id string, observedFence *time.Time, now time.Time) (bool, error) {
	if f.delErr != nil {
		return false, f.delErr
	}
	return f.MemoryMetadataStore.FinalizeOrphan(ctx, id, observedFence, now)
}
func (f failingMetaStore) DeleteRecord(ctx context.Context, id string) error {
	if f.delErr != nil {
		return f.delErr
	}
	return f.MemoryMetadataStore.DeleteRecord(ctx, id)
}
func (f failingMetaStore) Usage(ctx context.Context, c, tid string) (blob.UsageSummary, error) {
	if f.usageErr != nil {
		return blob.UsageSummary{}, f.usageErr
	}
	return f.MemoryMetadataStore.Usage(ctx, c, tid)
}

func TestBlobMemoryStoreAndErrorBranches(t *testing.T) {
	// Error interface methods.
	if blob.ErrNotFound.Code() != "BLOB_NOT_FOUND" || blob.ErrNotFound.HTTPStatus() != http.StatusNotFound {
		t.Fatal("blobError methods")
	}

	// Validation & constructor errors.
	if _, err := blob.NewRegistry(nil, nil); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	memProv := blob.NewMemoryProvider()
	memMeta := blob.NewMemoryMetadataStore()
	reg, err := blob.NewRegistry(memProv, memMeta)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{Name: "bad/name"}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{Name: "neg", MaxObjectBytes: -1}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	_ = reg.Register(blob.ContainerConfig{Name: "files"})
	if err := reg.Register(blob.ContainerConfig{Name: "files"}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal("duplicate register should fail")
	}
	if _, err := reg.Container("bad/name"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := blob.ContainerFor[struct{}](nil, "files"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := blob.ContainerFor[struct{}](reg, "bad/name"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}

	// Exercise MemoryProvider + MemoryMetadataStore full lifecycle!
	ctx := tenantScope(t, "t1")
	c, _ := reg.Container("files")
	obj, err := c.Stage(ctx, "readme.md", "", bytes.NewBufferString("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if exists, err := memProv.Exists(ctx, obj.StorageKey); err != nil || !exists {
		t.Fatalf("MemoryProvider.Exists: %v %v", exists, err)
	}
	if err := memProv.Put(ctx, "", nil, 0, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := memProv.Get(ctx, "missing"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := c.Commit(ctx, obj.ID); err != nil {
		t.Fatal(err)
	}
	// Duplicate commit fails with ErrStateConflict.
	if _, err := c.Commit(ctx, obj.ID); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("expected ErrStateConflict, got %v", err)
	}
	if _, err := c.Commit(ctx, "missing"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	_, rc, err := c.Open(ctx, obj.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()

	// Usage with both committed and staged.
	_, _ = c.Stage(ctx, "s2.md", "text/plain", bytes.NewBufferString("1234"))
	u, err := c.Usage(ctx)
	if err != nil || u.CommittedBytes != 3 || u.StagedBytes != 4 || u.ObjectCount != 1 {
		t.Fatalf("memory Usage: %+v %v", u, err)
	}
	if _, err := c.MarkDeleting(ctx, "missing"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := c.MarkDeleting(ctx, obj.ID); err != nil {
		t.Fatal(err)
	}
	rep, err := reg.CollectOrphans(ctx, 0)
	if err != nil || rep.Deleted != 1 {
		t.Fatalf("memory CollectOrphans: %+v %v", rep, err)
	}

	// Nil/invalid arg checks on Container methods.
	if _, err := c.Stage(nil, "a", "", bytes.NewBufferString("x")); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := c.Commit(ctx, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := c.Open(ctx, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := c.MarkDeleting(ctx, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := c.Usage(nil); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := reg.CollectOrphans(nil, 10); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}

	// Failure compensation & GC failure counters.
	boom := errors.New("boom")
	failMeta := failingMetaStore{MemoryMetadataStore: blob.NewMemoryMetadataStore(), insertErr: boom}
	regFail, _ := blob.NewRegistry(memProv, failMeta)
	cf, _ := regFail.Container("files")
	if _, err := cf.Stage(ctx, "x", "text/plain", bytes.NewBufferString("123")); !errors.Is(err, boom) {
		t.Fatalf("expected insertErr compensation, got %v", err)
	}
	regPutFail, _ := blob.NewRegistry(failingProvider{putErr: boom, delErr: boom}, blob.NewMemoryMetadataStore())
	cpf, _ := regPutFail.Container("files")
	if _, err := cpf.Stage(ctx, "x", "text/plain", bytes.NewBufferString("123")); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	// Quota error propagation and fail-closed registration without QuotaChecker.
	regQFail, _ := blob.NewRegistry(memProv, blob.NewMemoryMetadataStore(), blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) {
		return 0, boom
	}))
	_ = regQFail.Register(blob.ContainerConfig{Name: "q", QuotaFeature: "f"})
	cq, _ := regQFail.Container("q")
	if _, err := cq.Stage(ctx, "x", "text/plain", bytes.NewBufferString("123")); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	// GC error counting when provider.Delete or store.DeleteRecord fails.
	gcMeta := blob.NewMemoryMetadataStore()
	_ = gcMeta.ReserveAndInsertUploading(ctx, blob.Object{ID: "o1", Container: "files", StorageKey: "k1", State: blob.StateDeleting}, -1)
	regGCFail, _ := blob.NewRegistry(failingProvider{delErr: boom}, gcMeta)
	if rep, err := regGCFail.CollectOrphans(ctx, 10); err != nil || rep.Failed != 1 {
		t.Fatalf("expected Failed=1 on provider delete err, got %+v %v", rep, err)
	}
	regGCDelFail, _ := blob.NewRegistry(memProv, failingMetaStore{MemoryMetadataStore: gcMeta, delErr: boom})
	if rep, err := regGCDelFail.CollectOrphans(ctx, 10); err != nil || rep.Failed != 1 {
		t.Fatalf("expected Failed=1 on record delete err, got %+v %v", rep, err)
	}
	regGCListFail, _ := blob.NewRegistry(memProv, failingMetaStore{MemoryMetadataStore: gcMeta, listErr: boom})
	if _, err := regGCListFail.CollectOrphans(ctx, 10); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	// Overwrite + OverwritePolicy coverage.
	ovMeta := blob.NewMemoryMetadataStore()
	ovProv := blob.NewMemoryProvider()
	regOv, _ := blob.NewRegistry(ovProv, ovMeta, blob.WithOverwritePolicy(overwritePolicyFunc(func(context.Context, blob.Object, blob.Object) (bool, error) {
		return true, nil
	})))
	co, _ := regOv.Container("docs")
	if co.Provider() != ovProv {
		t.Fatal("Provider mismatch")
	}
	if _, err := co.Overwrite(nil, "id", "a", "text/plain", bytes.NewBufferString("x")); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := co.Overwrite(context.Background(), "id", "a", "text/plain", bytes.NewBufferString("x")); err == nil {
		t.Fatal("expected error for unscoped overwrite")
	}
	if _, err := co.Overwrite(ctx, "missing", "a", "text/plain", bytes.NewBufferString("x")); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	st1, _ := co.Stage(ctx, "f.txt", "text/plain", bytes.NewBufferString("v1"))
	cm1, _ := co.Commit(ctx, st1.ID)
	if _, err := co.Overwrite(ctx, cm1.ID, "f.txt", "text/plain", bytes.NewBufferString("v2")); err != nil {
		t.Fatal(err)
	}
	regOvErr, _ := blob.NewRegistry(ovProv, ovMeta, blob.WithOverwritePolicy(overwritePolicyFunc(func(context.Context, blob.Object, blob.Object) (bool, error) {
		return false, boom
	})))
	coErr, _ := regOvErr.Container("docs")
	if _, err := coErr.Overwrite(ctx, cm1.ID, "f.txt", "text/plain", bytes.NewBufferString("v3")); !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

type overwritePolicyFunc func(context.Context, blob.Object, blob.Object) (bool, error)

func (f overwritePolicyFunc) BeforeOverwrite(ctx context.Context, a, b blob.Object) (bool, error) {
	return f(ctx, a, b)
}

func TestV051AuditRegressionsBlob(t *testing.T) {
	memProv := blob.NewMemoryProvider()
	memMeta := blob.NewMemoryMetadataStore()
	reg, err := blob.NewRegistry(memProv, memMeta)
	if err != nil {
		t.Fatal(err)
	}

	// BLOB-1a: Strict container name validation in Register and Container.
	badNames := []string{
		"", ".", "..", "a..b", "a/b", `a\b`, "a:b", "a\x00b",
		"-lead", ".lead", "has space", strings.Repeat("a", 129),
	}
	for _, name := range badNames {
		if err := reg.Register(blob.ContainerConfig{Name: name}); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Register(%q) expected ErrInvalid, got %v", name, err)
		}
		if _, err := reg.Container(name); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("Container(%q) expected ErrInvalid, got %v", name, err)
		}
	}
	// Valid container names succeed.
	if err := reg.Register(blob.ContainerConfig{Name: "App.Files_v1-prod", MaxObjectBytes: math.MaxInt64}); err != nil {
		t.Fatalf("valid container name failed: %v", err)
	}

	// BLOB-1b: Path traversal in tenantID / scopeKind / scopeID rejected before path.Join.
	for _, ref := range []scope.ScopeRef{
		{TenantID: "../evil", Kind: "tenant", ID: "../evil"},
		{TenantID: "t1", Kind: "ten/ant", ID: "id1"},
		{TenantID: "t1", Kind: "org.organization", ID: `a\b`},
		{TenantID: "t1", Kind: "org.organization", ID: "a\x00b"},
	} {
		badCtx := customScope(t, ref)
		c, _ := reg.Container("App.Files_v1-prod")
		if _, err := c.Stage(badCtx, "f.txt", "text/plain", bytes.NewBufferString("x")); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for scope %+v, got %v", ref, err)
		}
	}

	// BLOB-2a: MaxObjectBytes == math.MaxInt64 does not overflow LimitReader.
	ctx := tenantScope(t, "t1")
	cMax, _ := reg.Container("App.Files_v1-prod")
	objMax, err := cMax.Stage(ctx, "ok.txt", "text/plain", bytes.NewBufferString("hello"))
	if err != nil || objMax.SizeBytes != 5 {
		t.Fatalf("MaxInt64 MaxObjectBytes stage failed: %+v %v", objMax, err)
	}

	// BLOB-2b: Quota overflow check (usage + n would overflow int64 if added directly).
	ovfMeta := blob.NewMemoryMetadataStore()
	_ = ovfMeta.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "huge-1", Container: "qovf", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		SizeBytes: math.MaxInt64 - 2, State: blob.StateCommitted,
	}, -1)
	regOvf, _ := blob.NewRegistry(blob.NewMemoryProvider(), ovfMeta, blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) {
		return math.MaxInt64, nil
	}))
	_ = regOvf.Register(blob.ContainerConfig{Name: "qovf", QuotaFeature: "cap"})
	cOvf, _ := regOvf.Container("qovf")
	if _, err := cOvf.Stage(ctx, "over.txt", "text/plain", bytes.NewBufferString("12345")); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("quota overflow check expected ErrQuotaExceeded, got %v", err)
	}

	// BLOB-2c: Overwrite runs BeforeOverwrite BEFORE Commit; on error, staged blob is marked deleting
	// and collected by CollectOrphans (no committed blob leak!).
	boom := errors.New("archive-failed")
	ovProv := blob.NewMemoryProvider()
	ovMeta := blob.NewMemoryMetadataStore()
	failHook := true
	regOv, _ := blob.NewRegistry(ovProv, ovMeta, blob.WithOverwritePolicy(overwritePolicyFunc(func(_ context.Context, _ blob.Object, replacement blob.Object) (bool, error) {
		if replacement.State != blob.StateStaged {
			t.Errorf("expected replacement to be StateStaged in BeforeOverwrite, got %s", replacement.State)
		}
		if failHook {
			return false, boom
		}
		return false, nil
	})))
	co, _ := regOv.Container("docs")
	s1, _ := co.Stage(ctx, "f.txt", "text/plain", bytes.NewBufferString("v1"))
	o1, _ := co.Commit(ctx, s1.ID)
	if _, err := co.Overwrite(ctx, o1.ID, "f.txt", "text/plain", bytes.NewBufferString("v2")); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	// Staged replacement must be marked deleting and collectable by CollectOrphans immediately!
	gcRep, err := regOv.CollectOrphans(ctx, 20)
	if err != nil || gcRep.Deleted != 1 {
		t.Fatalf("failed overwrite staged blob should be GC'd: %+v %v", gcRep, err)
	}
	// Usage should only reflect o1 (2 bytes), zero leaked bytes!
	u, _ := co.Usage(ctx)
	if u.CommittedBytes != 2 || u.StagedBytes != 0 || u.ObjectCount != 1 {
		t.Fatalf("unexpected usage after failed overwrite GC: %+v", u)
	}

	// BLOB-2d: Concurrent Overwrite race when preserveOld == false -> MarkDeletingIfCommitted returns ErrStateConflict!
	raceReg, _ := blob.NewRegistry(ovProv, ovMeta, blob.WithOverwritePolicy(overwritePolicyFunc(func(pctx context.Context, existing, _ blob.Object) (bool, error) {
		// Simulate concurrent overwriter transitioning existing to deleting before this call finishes.
		_, _ = co.MarkDeleting(pctx, existing.ID)
		return false, nil
	})))
	cRace, _ := raceReg.Container("docs")
	if _, err := cRace.Overwrite(ctx, o1.ID, "f.txt", "text/plain", bytes.NewBufferString("v3")); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("concurrent overwrite expected ErrStateConflict, got %v", err)
	}

	// BLOB-2e: Container.DeleteRecord removes owned record and ignores missing record.
	sDel, _ := co.Stage(ctx, "del.txt", "text/plain", bytes.NewBufferString("1234"))
	oDel, _ := co.Commit(ctx, sDel.ID)
	if err := co.DeleteRecord(nil, oDel.ID); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := co.DeleteRecord(context.Background(), oDel.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := co.DeleteRecord(ctx, oDel.ID); err != nil {
		t.Fatalf("DeleteRecord failed: %v", err)
	}
	if err := co.DeleteRecord(ctx, oDel.ID); err != nil {
		t.Fatalf("idempotent DeleteRecord failed: %v", err)
	}
	if _, _, err := co.Open(ctx, oDel.ID); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteRecord, got %v", err)
	}

	// BLOB-3a: Reject reserved TenantID == "_host" on multi-tenant container!
	hostSpoofCtx := customScope(t, scope.ScopeRef{TenantID: "_host", Kind: "tenant", ID: "_host"})
	if _, err := co.Stage(hostSpoofCtx, "spoof.txt", "text/plain", bytes.NewBufferString("x")); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for reserved _host tenant, got %v", err)
	}

	// BLOB-3b: Max size enforcement on streaming (non-Len) io.Reader stops cleanly with ErrObjectTooLarge.
	_ = reg.Register(blob.ContainerConfig{Name: "small", MaxObjectBytes: 4})
	cSmall, _ := reg.Container("small")
	streamReader := io.NopCloser(strings.NewReader("0123456789"))
	if _, err := cSmall.Stage(ctx, "stream.bin", "application/octet-stream", streamReader); !errors.Is(err, blob.ErrObjectTooLarge) {
		t.Fatalf("streaming reader expected ErrObjectTooLarge, got %v", err)
	}
	if _, err := cSmall.Stage(ctx, "sized.bin", "application/octet-stream", bytes.NewReader([]byte("0123456789"))); !errors.Is(err, blob.ErrObjectTooLarge) {
		t.Fatalf("sized reader expected ErrObjectTooLarge, got %v", err)
	}

	// BLOB-3c: Commit rejects expired staged blob & DeleteRecord only deletes StateDeleting!
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	gcExpProv := blob.NewMemoryProvider()
	gcExpMeta := blob.NewMemoryMetadataStore()
	gcExpReg, _ := blob.NewRegistry(gcExpProv, gcExpMeta, blob.WithClock(clock.Func(func() time.Time { return now })))
	_ = gcExpReg.Register(blob.ContainerConfig{Name: "gc", StagingTTL: 5 * time.Minute})
	cGC, _ := gcExpReg.Container("gc")
	expStaged, err := cGC.Stage(ctx, "exp.txt", "text/plain", bytes.NewBufferString("data"))
	if err != nil {
		t.Fatal(err)
	}
	// Direct DeleteRecord on staged/committed must NOT delete the record.
	_ = gcExpMeta.DeleteRecord(ctx, expStaged.ID)
	if _, ok, _ := gcExpMeta.Get(ctx, expStaged.ID, "gc", "t1", "tenant", "t1"); !ok {
		t.Fatal("DeleteRecord deleted non-deleting staged record")
	}
	// Advance clock to exact expiry -> Commit MUST fail with ErrStateConflict!
	now = now.Add(5 * time.Minute)
	if _, err := cGC.Commit(ctx, expStaged.ID); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("Commit on expired staged blob expected ErrStateConflict, got %v", err)
	}
	// CollectOrphans atomically claims expired staged -> deleting -> deletes bytes & record.
	if rep, err := gcExpReg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 1 {
		t.Fatalf("CollectOrphans on expired staged: %+v %v", rep, err)
	}
	if exists, _ := gcExpProv.Exists(ctx, expStaged.StorageKey); exists {
		t.Fatal("expired staged bytes should be deleted")
	}

	// BLOB-3d: Barrier concurrency race between Commit and CollectOrphans:
	// NEVER end up with a committed object whose physical bytes were deleted!
	for iter := 0; iter < 15; iter++ {
		t0 := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		var curMu = make(chan struct{}, 1)
		curMu <- struct{}{}
		curTime := t0
		getNow := func() time.Time {
			<-curMu
			v := curTime
			curMu <- struct{}{}
			return v
		}
		p := blob.NewMemoryProvider()
		m := blob.NewMemoryMetadataStore()
		rr, _ := blob.NewRegistry(p, m, blob.WithClock(clock.Func(getNow)))
		_ = rr.Register(blob.ContainerConfig{Name: "race", StagingTTL: time.Second})
		cr, _ := rr.Container("race")
		st, err := cr.Stage(ctx, "r.txt", "text/plain", bytes.NewBufferString("payload"))
		if err != nil {
			t.Fatal(err)
		}
		// Advance clock past TTL so CollectOrphans sees it as orphan, while Commit also races.
		<-curMu
		curTime = t0.Add(2 * time.Second)
		curMu <- struct{}{}

		start := make(chan struct{})
		commitErrCh := make(chan error, 1)
		gcErrCh := make(chan error, 1)
		go func() {
			<-start
			_, err := cr.Commit(ctx, st.ID)
			commitErrCh <- err
		}()
		go func() {
			<-start
			_, err := rr.CollectOrphans(ctx, 10)
			gcErrCh <- err
		}()
		close(start)
		cErr := <-commitErrCh
		gErr := <-gcErrCh
		if gErr != nil {
			t.Fatalf("GC err: %v", gErr)
		}
		if cErr == nil {
			// If Commit won, physical bytes MUST still exist!
			if ok, _ := p.Exists(ctx, st.StorageKey); !ok {
				t.Fatal("DATA LOSS: Commit succeeded but CollectOrphans deleted physical bytes!")
			}
		}
	}

	// BLOB-3e: ClaimExpiredOrphan returning false (committed concurrently) skips physical delete!
	commitWonProv := blob.NewMemoryProvider()
	commitWonMeta := blob.NewMemoryMetadataStore()
	_ = commitWonProv.Put(ctx, "k-won", bytes.NewBufferString("keep"), 4, "text/plain")
	// Store object as committed, but fake ListOrphans returning stale snapshot with StateStaged.
	_ = commitWonMeta.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "won1", Container: "files", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		StorageKey: "k-won", State: blob.StateCommitted,
	}, -1)
	staleStore := staleOrphanStore{
		MemoryMetadataStore: commitWonMeta,
		orphans: []blob.Object{{
			ID: "won1", Container: "files", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			StorageKey: "k-won", State: blob.StateStaged,
		}},
	}
	staleReg, _ := blob.NewRegistry(commitWonProv, staleStore, blob.WithClock(clock.Func(func() time.Time { return now })))
	if rep, err := staleReg.CollectOrphans(ctx, 10); err != nil || rep.Deleted != 0 {
		t.Fatalf("stale orphan must NOT be deleted when ClaimExpiredStaged returns false: %+v %v", rep, err)
	}
	if ok, _ := commitWonProv.Exists(ctx, "k-won"); !ok {
		t.Fatal("physical bytes for concurrently committed blob were deleted!")
	}
}

type staleOrphanStore struct {
	*blob.MemoryMetadataStore
	orphans []blob.Object
}

func (s staleOrphanStore) ListOrphans(context.Context, time.Time, int) ([]blob.Object, error) {
	return s.orphans, nil
}

// nonReplaceStore wraps *MemoryMetadataStore without exposing Replace, covering
// the non-atomic MetadataStore fallback in overwriteStaged and MarkDeletingIfCommitted.
type nonReplaceStore struct {
	blob.MetadataStore
	failCommit bool
}

func (s nonReplaceStore) Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (blob.Object, error) {
	if s.failCommit {
		return blob.Object{}, blob.ErrStateConflict
	}
	return s.MetadataStore.Commit(ctx, id, container, tenantID, scopeKind, scopeID, committedAt)
}

func TestMemoryStoreFenceAndNonAtomicOverwriteBranches(t *testing.T) {
	ctx := tenantScope(t, "t1")
	now := time.Now().UTC().Truncate(time.Microsecond)
	m := blob.NewMemoryMetadataStore()

	// MemoryMetadataStore.MarkDeletingIfCommitted & FinalizeOrphan edge branches.
	if _, err := m.MarkDeletingIfCommitted(ctx, "missing", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("MarkDeletingIfCommitted missing = %v", err)
	}
	if _, err := m.FinalizeOrphan(ctx, " ", nil, now); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("FinalizeOrphan empty = %v", err)
	}
	if ok, err := m.FinalizeOrphan(ctx, "missing", nil, now); err != nil || ok {
		t.Fatalf("FinalizeOrphan missing = %v %v", ok, err)
	}
	if err := m.AbandonUpload(ctx, "", "tok", now, now); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("AbandonUpload empty = %v", err)
	}
	if err := m.AbandonUpload(ctx, "missing", "tok", now, now); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("AbandonUpload missing = %v", err)
	}

	lease := now.Add(time.Minute)
	exp := now.Add(time.Hour)
	_ = m.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "s1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "a.txt", StorageKey: "k1", SizeBytes: 2, State: blob.StateUploading,
		UploadToken: "tok1", UploadLeaseUntil: &lease, CreatedAt: now,
	}, -1)
	if _, err := m.MarkDeletingIfCommitted(ctx, "s1", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("MarkDeletingIfCommitted uploading = %v", err)
	}
	_ = m.CompleteUpload(ctx, "s1", "tok1", now, exp)
	_, _ = m.Commit(ctx, "s1", "docs", "t1", "tenant", "t1", now)
	if err := m.AbandonUpload(ctx, "s1", "tok1", now, lease); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("AbandonUpload committed = %v", err)
	}
	if _, err := m.MarkDeletingIfCommitted(ctx, "s1", "docs", "t1", "tenant", "t1"); err != nil {
		t.Fatalf("MarkDeletingIfCommitted committed = %v", err)
	}
	// Extend fence on deleting row, verify nil/mismatched/unexpired FinalizeOrphan returns false, then exact expired succeeds.
	if err := m.AbandonUpload(ctx, "s1", "tok1", now, lease); err != nil {
		t.Fatalf("AbandonUpload deleting = %v", err)
	}
	if ok, err := m.FinalizeOrphan(ctx, "s1", nil, lease); err != nil || ok {
		t.Fatalf("FinalizeOrphan nil fence on fenced row = %v %v", ok, err)
	}
	wrongFence := lease.Add(-time.Second)
	if ok, err := m.FinalizeOrphan(ctx, "s1", &wrongFence, lease); err != nil || ok {
		t.Fatalf("FinalizeOrphan wrong fence = %v %v", ok, err)
	}
	if ok, err := m.FinalizeOrphan(ctx, "s1", &lease, now); err != nil || ok {
		t.Fatalf("FinalizeOrphan unexpired = %v %v", ok, err)
	}
	if ok, err := m.FinalizeOrphan(ctx, "s1", &lease, lease); err != nil || !ok {
		t.Fatalf("FinalizeOrphan exact expired = %v %v", ok, err)
	}

	// Container.DeleteRecord on fenced deleting tombstone (unexpired -> ErrStateConflict; expired -> deleted).
	cur := now
	prov := blob.NewMemoryProvider()
	regFenced, _ := blob.NewRegistry(prov, m, blob.WithClock(clock.Func(func() time.Time { return cur })))
	cf, _ := regFenced.Container("docs")
	_ = m.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "f1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "f.txt", StorageKey: "kf1", SizeBytes: 2, State: blob.StateDeleting,
		UploadLeaseUntil: &lease, CreatedAt: now,
	}, -1)
	if err := cf.DeleteRecord(ctx, "f1"); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("DeleteRecord before fence = %v, want ErrStateConflict", err)
	}
	cur = lease
	if err := cf.DeleteRecord(ctx, "f1"); err != nil {
		t.Fatalf("DeleteRecord after fence = %v", err)
	}

	// Non-Replace MetadataStore fallback in overwriteStaged (outside UOW rejected; inside UOW succeeds & handles Commit failure).
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uow.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	baseMeta := blob.NewMemoryMetadataStore()
	nrStore := &nonReplaceStore{MetadataStore: baseMeta}
	regNR, _ := blob.NewRegistry(prov, nrStore, blob.WithClock(clock.Func(func() time.Time { return now })))
	cnr, _ := regNR.Container("docs")
	stA, _ := cnr.Stage(ctx, "n.txt", "text/plain", bytes.NewBufferString("v1"))
	cmA, _ := cnr.Commit(ctx, stA.ID)
	if _, err := cnr.Overwrite(ctx, cmA.ID, "n.txt", "text/plain", bytes.NewBufferString("v2")); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("non-Replace standalone Overwrite = %v, want ErrStateConflict", err)
	}
	stB, _ := cnr.Stage(ctx, "n.txt", "text/plain", bytes.NewBufferString("v2"))
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		rep, err := cnr.OverwriteFromStaged(txCtx, cmA.ID, stB.ID)
		if err != nil {
			return err
		}
		cmA = rep
		return nil
	}); err != nil {
		t.Fatalf("non-Replace OverwriteFromStaged in UOW = %v", err)
	}
	stC, _ := cnr.Stage(ctx, "n.txt", "text/plain", bytes.NewBufferString("v3"))
	nrStore.failCommit = true
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := cnr.OverwriteFromStaged(txCtx, cmA.ID, stC.ID)
		return err
	}); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("non-Replace failing Commit in UOW = %v, want ErrStateConflict", err)
	}
}

type anyScopeProv struct{ kind string }

func (p anyScopeProv) Kinds() []string { return []string{p.kind} }
func (p anyScopeProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (anyScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func customScope(t *testing.T, ref scope.ScopeRef) context.Context {
	t.Helper()
	r, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, ref.TenantID, true
	}, anyScopeProv{kind: ref.Kind})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := r.Bind(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}
