package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

func blobStores(t *testing.T) map[string]func(*testing.T) blob.MetadataStore {
	t.Helper()
	return map[string]func(*testing.T) blob.MetadataStore{
		"memory": func(*testing.T) blob.MetadataStore { return blob.NewMemoryMetadataStore() },
		"sqlite": func(t *testing.T) blob.MetadataStore { _, st := openTestBlobSQLite(t); return st },
	}
}

func uploadingRow(id string, now, leaseUntil time.Time) blob.Object {
	exp := now.Add(time.Hour)
	return blob.Object{
		ID: id, Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: id, StorageKey: "t1/tenant/t1/docs/" + id, ContentType: "text/plain",
		SizeBytes: 10, State: blob.StateUploading, UploadToken: "tok-" + id,
		UploadLeaseUntil: &leaseUntil, ExpiresAt: &exp, CreatedAt: now,
	}
}

// M-05: the upload lease is a hard lease. Promotion requires lease > now and
// reclamation requires lease <= now, so exactly one of them can win.
func TestReviewCompleteUploadHardLeaseBoundaries(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			t0 := clock.SentinelTime.UTC()
			lease := t0.Add(30 * time.Second)
			for _, id := range []string{"before", "exact", "expired", "claimed"} {
				if err := st.ReserveAndInsertUploading(ctx, uploadingRow(id, t0, lease), -1); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.CompleteUpload(ctx, "before", "tok-before", lease.Add(-time.Millisecond), lease.Add(time.Hour)); err != nil {
				t.Fatalf("one tick before expiry = %v, want promotion", err)
			}
			if err := st.CompleteUpload(ctx, "exact", "tok-exact", lease, lease.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("exact expiry = %v, want ErrStateConflict", err)
			}
			if claimed, err := st.ClaimExpiredOrphan(ctx, "exact", lease, lease.Add(time.Minute)); err != nil || !claimed {
				t.Fatalf("exact expiry must be reclaimable: %v %v", claimed, err)
			}
			after := lease.Add(time.Second)
			if err := st.CompleteUpload(ctx, "expired", "tok-expired", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("expired lease without GC = %v, want ErrStateConflict", err)
			}
			if obj, ok, err := st.Get(ctx, "expired", "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateUploading {
				t.Fatalf("rejected promotion changed the row: %+v %v %v", obj, ok, err)
			}
			if claimed, err := st.ClaimExpiredOrphan(ctx, "claimed", after, after.Add(time.Minute)); err != nil || !claimed {
				t.Fatalf("claim = %v %v", claimed, err)
			}
			if err := st.CompleteUpload(ctx, "claimed", "tok-claimed", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("promotion after GC claim = %v, want ErrStateConflict", err)
			}
			if obj, ok, err := st.Get(ctx, "before", "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateStaged {
				t.Fatalf("promoted row = %+v %v %v", obj, ok, err)
			}
		})
	}
}

// M-04: an uploader crashes after GC reclaimed its expired row and its Put lands
// afterwards. No uploader cleanup runs; the fenced tombstone alone must lead GC
// to delete the late bytes, and the quota ledger must stay consistent.
func TestReviewLateWriteAfterGCSurvivesUploaderCrash(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			st := open(t)
			clk := clock.NewFake(clock.SentinelTime)
			prov := blob.NewMemoryProvider()
			reg, err := blob.NewRegistry(prov, st, blob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}); err != nil {
				t.Fatal(err)
			}
			ctx := tenantScope(t, "t1")
			gcCtx := context.Background()
			now := clk.Now().UTC()
			row := uploadingRow("crashed", now, now.Add(30*time.Second))
			if err := st.ReserveAndInsertUploading(gcCtx, row, 100); err != nil {
				t.Fatal(err)
			}

			clk.Advance(31 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Fenced != 1 || rep.Deleted != 0 {
				t.Fatalf("reclaim = %+v %v", rep, err)
			}
			if obj, ok, err := st.Get(gcCtx, row.ID, "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateDeleting || obj.UploadLeaseUntil == nil {
				t.Fatalf("reclaimed upload lost its fenced tombstone: %+v %v %v", obj, ok, err)
			}
			c, _ := reg.Container("docs")
			if u, err := c.Usage(ctx); err != nil || u.StagedBytes != 0 {
				t.Fatalf("reclaim did not release quota: %+v %v", u, err)
			}

			// The crashed uploader's in-flight remote write completes now.
			if err := prov.Put(gcCtx, row.StorageKey, bytes.NewBufferString("late bytes"), 10, "text/plain"); err != nil {
				t.Fatal(err)
			}
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Scanned != 0 {
				t.Fatalf("fenced tombstone collected early: %+v %v", rep, err)
			}

			clk.Advance(30 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Deleted != 1 || rep.Failed != 0 {
				t.Fatalf("post-fence GC = %+v %v", rep, err)
			}
			if exists, err := prov.Exists(gcCtx, row.StorageKey); err != nil || exists {
				t.Fatalf("late bytes leaked after crash: exists=%v err=%v", exists, err)
			}
			if _, ok, err := st.Get(gcCtx, row.ID, "docs", "t1", "tenant", "t1"); err != nil || ok {
				t.Fatalf("tombstone not removed after final GC: %v %v", ok, err)
			}
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Scanned != 0 {
				t.Fatalf("repeated GC not idempotent: %+v %v", rep, err)
			}
			// The released reservation is reusable up to the full hard limit.
			if err := st.ReserveAndInsertUploading(gcCtx, uploadingRow("after", clk.Now(), clk.Now().Add(time.Minute)), 10); err != nil {
				t.Fatalf("quota ledger drifted after reclaim: %v", err)
			}
		})
	}
}

type ctxBoundPutProvider struct {
	*blob.MemoryProvider
	entered chan string
}

func (p *ctxBoundPutProvider) Put(ctx context.Context, key string, _ io.Reader, _ int64, _ string) error {
	p.entered <- key
	<-ctx.Done()
	return ctx.Err()
}

type failingRenewStore struct{ blob.MetadataStore }

func (failingRenewStore) RenewUploadLease(context.Context, string, string, time.Time, time.Time) error {
	return errors.New("metadata database unreachable")
}

// M-04: a live uploader that can no longer confirm its lease must stop writing,
// and its unknown Put outcome must leave a fenced tombstone with quota released.
func TestReviewStageCancelsPutWhenLeaseCannotBeConfirmed(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			inner := open(t)
			clk := clock.NewFake(clock.SentinelTime)
			prov := &ctxBoundPutProvider{MemoryProvider: blob.NewMemoryProvider(), entered: make(chan string, 1)}
			reg, err := blob.NewRegistry(prov, failingRenewStore{inner}, blob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}); err != nil {
				t.Fatal(err)
			}
			c, _ := reg.Container("docs")
			ctx := tenantScope(t, "t1")
			done := make(chan error, 1)
			go func() {
				_, err := c.Stage(ctx, "slow", "text/plain", bytes.NewBufferString("0123456789"))
				done <- err
			}()
			var key string
			select {
			case key = <-prov.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("Put did not start")
			}
			clk.Advance(15 * time.Second) // renewal fails, lease still confirmed until +30s
			select {
			case err := <-done:
				t.Fatalf("Put cancelled while the lease was still valid: %v", err)
			default:
			}
			clk.Advance(16 * time.Second)
			var stageErr error
			select {
			case stageErr = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Put kept running after the lease could not be confirmed")
			}
			if !errors.Is(stageErr, context.Canceled) {
				t.Fatalf("Stage err = %v, want cancelled Put", stageErr)
			}
			if exists, _ := prov.Exists(context.Background(), key); exists {
				t.Fatal("cancelled Put left bytes")
			}
			if u, err := c.Usage(ctx); err != nil || u.StagedBytes != 0 {
				t.Fatalf("quota not released: %+v %v", u, err)
			}
			if early, err := inner.ListOrphans(context.Background(), clk.Now(), 10); err != nil || len(early) != 0 {
				t.Fatalf("fenced tombstone visible before fence: %+v %v", early, err)
			}
			clk.Advance(30 * time.Second)
			if left, err := inner.ListOrphans(context.Background(), clk.Now(), 10); err != nil || len(left) != 1 || left[0].StorageKey != key {
				t.Fatalf("unknown Put outcome lost its tombstone: %+v %v", left, err)
			}
		})
	}
}
