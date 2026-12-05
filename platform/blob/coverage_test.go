package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/blob"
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

func (f failingMetaStore) InsertStaged(ctx context.Context, o blob.Object) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	return f.MemoryMetadataStore.InsertStaged(ctx, o)
}
func (f failingMetaStore) ListOrphans(ctx context.Context, now time.Time, limit int) ([]blob.Object, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.MemoryMetadataStore.ListOrphans(ctx, now, limit)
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
	// Quota error propagation.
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
	_ = gcMeta.InsertStaged(ctx, blob.Object{ID: "o1", Container: "files", StorageKey: "k1", State: blob.StateDeleting})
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
