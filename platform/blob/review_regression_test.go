package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

type lateDeleteFailure struct {
	*barrierPutProvider
	fail atomic.Bool
}

func (p *lateDeleteFailure) Delete(ctx context.Context, key string) error {
	if p.fail.Load() {
		return errors.New("storage unavailable")
	}
	return p.MemoryProvider.Delete(ctx, key)
}

func TestReviewLateUploadCleanupFailureRetainsDurableTombstone(t *testing.T) {
	_, store := openTestBlobSQLite(t)
	clk := clock.NewFake(clock.SentinelTime)
	provider := &lateDeleteFailure{barrierPutProvider: newBarrierPutProvider()}
	reg, err := blob.NewRegistry(provider, store, blob.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: time.Second}); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("docs")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantScope(t, "t1")
	done := make(chan error, 1)
	go func() { _, err := c.Stage(ctx, "late", "text/plain", bytes.NewBufferString("late bytes")); done <- err }()
	var key string
	select {
	case key = <-provider.putEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Put did not enter")
	}
	clk.Advance(2 * time.Second)
	if report, err := reg.CollectOrphans(ctx, 10); err != nil || report.Fenced != 1 {
		t.Fatalf("GC=%+v err=%v", report, err)
	}
	// The uploader stalls beyond the late-write fence, so GC removes the last
	// record before the Put lands: cleanup alone must restore a tombstone.
	clk.Advance(time.Second)
	if report, err := reg.CollectOrphans(ctx, 10); err != nil || report.Deleted != 1 {
		t.Fatalf("post-fence GC=%+v err=%v", report, err)
	}
	provider.fail.Store(true)
	close(provider.putRelease)
	select {
	case err := <-done:
		if !errors.Is(err, blob.ErrStateConflict) {
			t.Fatalf("Stage err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stage stuck")
	}
	orphans, err := store.ListOrphans(ctx, clk.Now(), 10)
	if err != nil || len(orphans) != 1 || orphans[0].State != blob.StateDeleting || orphans[0].StorageKey != key {
		t.Fatalf("late bytes lost durable tracking: %+v err=%v", orphans, err)
	}
	provider.fail.Store(false)
	if report, err := reg.CollectOrphans(ctx, 10); err != nil || report.Deleted != 1 {
		t.Fatalf("retry GC=%+v err=%v", report, err)
	}
	if exists, err := provider.Exists(ctx, key); err != nil || exists {
		t.Fatalf("late bytes retained after recovery: %v %v", exists, err)
	}
}

type expireReplacement struct{ clock *clock.Fake }

func (p expireReplacement) BeforeOverwrite(context.Context, blob.Object, blob.Object) (bool, error) {
	p.clock.Advance(time.Hour)
	return false, nil
}

func TestReviewGCRejectsActiveUOWBeforePhysicalDelete(t *testing.T) {
	res, store := openTestBlobSQLite(t)
	provider := blob.NewMemoryProvider()
	clk := clock.NewFake(clock.SentinelTime)
	reg, err := blob.NewRegistry(provider, store, blob.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("docs")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantScope(t, "t1")
	obj, err := c.Stage(ctx, "old", "text/plain", bytes.NewBufferString("original"))
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	mgr, err := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("rollback")
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := reg.CollectOrphans(work, 10); !errors.Is(err, blob.ErrStateConflict) {
			t.Errorf("GC in UOW = %v", err)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if exists, err := provider.Exists(ctx, obj.StorageKey); err != nil || !exists {
		t.Fatalf("rollback lost bytes: exists=%v err=%v", exists, err)
	}
}

func TestReviewStandaloneOverwriteFailurePreservesOriginal(t *testing.T) {
	_, store := openTestBlobSQLite(t)
	clk := clock.NewFake(clock.SentinelTime)
	reg, err := blob.NewRegistry(blob.NewMemoryProvider(), store, blob.WithClock(clk), blob.WithOverwritePolicy(expireReplacement{clock: clk}))
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("docs")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantScope(t, "t1")
	staged, err := c.Stage(ctx, "original", "text/plain", bytes.NewBufferString("original"))
	if err != nil {
		t.Fatal(err)
	}
	old, err := c.Commit(ctx, staged.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Overwrite(ctx, old.ID, "replacement", "text/plain", bytes.NewBufferString("new")); err == nil {
		t.Fatal("expired replacement accepted")
	}
	_, reader, err := c.Open(ctx, old.ID)
	if err != nil {
		t.Fatalf("failed replacement hid original: %v", err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != "original" {
		t.Fatalf("old data=%q err=%v", data, err)
	}
}
